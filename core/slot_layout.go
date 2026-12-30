package msx

import (
	"fmt"
	"go.one-one.info/vsxnova/internal/localize"
	"slices"
)

const (
	diskSlotDevice           = "Disk ROM"
	consoleSlotDevice        = "Service console ROM"
	networkServiceSlotDevice = "Network service ROM"
)

// SlotPlan records the configured occupants of the expansion slots.
// The main BIOS/BASIC in primary slot 0 is implicit.
type SlotPlan struct {
	Expanded bool                     `json:"expanded"`
	Primary1 string                   `json:"primary1"`
	Slot1    [SubslotCount - 1]string `json:"slot1"`
	Slot2    [SubslotCount]string     `json:"slot2"`
	Slot3    [SubslotCount]string     `json:"slot3"`
	SubROM   bool                     `json:"subROM"`
}

type SlotCapacityError struct {
	Device string
}

func (e *SlotCapacityError) Error() string {
	return fmt.Sprintf("no free subslot for %s", e.Device)
}

func (l SlotPlan) HasDiskROM() bool {
	return l.Slot3[1] == diskSlotDevice || slices.Contains(l.Slot2[:], diskSlotDevice) ||
		slices.Contains(l.Slot1[:], diskSlotDevice)
}

func (r ROMSet) slotRequirements() (SlotPlan, []string, error) {
	if r.MusicalMemoryMapper && r.DenYoNet != nil {
		return SlotPlan{}, nil, localize.Errorf("DenYoNet and Musical Memory Mapper require slot 2-0")
	}
	layout := SlotPlan{
		Expanded: r.ExpandCartridgeSlot,
		Primary1: "MegaRAM",
		SubROM:   len(r.XBIOS) >= PageSize,
		Slot3:    [SubslotCount]string{2: "Main RAM"},
	}
	switch {
	case len(r.SunriseCartridge) == SunriseROMSize:
		layout.Primary1 = "Sunrise BIOS"
	case r.Cartridge != nil || r.EmptyCartridgeSlot:
		layout.Primary1 = "Cartridge"
	}
	for i, addon := range r.CartridgeAddons {
		layout.Slot1[i] = string(addon)
	}
	if r.MusicalMemoryMapper {
		layout.Slot2[0] = "Musical Memory Mapper"
	} else if r.DenYoNet != nil {
		// During C-BIOS startup the DenYoNet ROM uses the slot mirror
		// to select its W5100 window. Only subslot 0 works at that point.
		layout.Slot2[0] = "DenYoNet"
	}
	if len(r.KNJDRV) >= PageSize {
		layout.Slot2[1] = "KNJDRV"
	}
	if len(r.FSCA1ROM) == FSCA1ROMSize {
		layout.Slot2[2] = "Panasonic FS-CA1"
	} else if len(r.MSXAudioROM) >= PageSize {
		layout.Slot2[2] = "MSX-AUDIO ROM"
	}
	if len(r.FMMIDI) >= PageSize {
		layout.Slot2[3] = "FM/MIDI ROM"
	}
	if r.Layout == YIS805 && len(r.Painter) >= PageSize {
		layout.Slot3[0] = "Painter ROM"
	}
	if r.R800Compatibility && len(r.TurboROpening) >= PageSize {
		if layout.Slot3[0] == "" {
			layout.Slot3[0] = "Turbo R opening ROM"
		} else if len(r.Painter) < 2*PageSize {
			layout.Slot3[0] = "Painter ROM + Turbo R opening ROM"
		}
	}
	var requests []string
	switch {
	case len(r.Serial) != 0:
		layout.Slot3[1] = "Classroom RS-232 ROM"
		if len(r.Disk) >= PageSize {
			requests = append(requests, diskSlotDevice)
		}
	case len(r.Disk) >= PageSize:
		layout.Slot3[1] = diskSlotDevice
	case len(r.VSX) >= PageSize:
		layout.Slot3[1] = "VSX ROM"
	case len(r.Nextor) >= PageSize:
		layout.Slot3[1] = "Nextor ROM"
	case r.Layout == YIS503IIIR && len(r.CPM) >= PageSize:
		layout.Slot3[1] = "CP/M NET-SHELL ROM"
	}
	if len(r.Console) >= PageSize {
		if layout.Slot3[1] == "" {
			layout.Slot3[1] = consoleSlotDevice
		} else {
			requests = append(requests, consoleSlotDevice)
		}
	}
	switch {
	case len(r.SFGROM) != 0:
		layout.Slot3[3] = "Yamaha SFG"
	case len(r.StandardSerial) != 0:
		layout.Slot3[3] = "SVI-757"
	case len(r.Network) != 0:
		layout.Slot3[3] = "MIDINET"
	}
	if len(r.NetworkService) >= PageSize {
		requests = append(requests, networkServiceSlotDevice)
	}
	if r.GR8Net != nil {
		requests = append(requests, "GR8NET")
	}
	for _, profile := range r.SoundCartridges {
		requests = append(requests, string(profile))
	}
	return layout, requests, nil
}

func slotDeviceName(device string) string {
	switch SoundCartridgeProfile(device) {
	case SoundCartridgeSnatcher:
		return "Konami SCC+ (Snatcher)"
	case SoundCartridgeSDSnatcher:
		return "Konami SCC+ (SD Snatcher)"
	case SoundCartridgeExpanded:
		return "Konami SCC+ (128 KiB)"
	default:
		return device
	}
}

// PlanSlots places mandatory ROMs first, then allocates whole free subslots.
func (r ROMSet) PlanSlots() (SlotPlan, error) {
	layout, requests, err := r.slotRequirements()
	if err != nil {
		return SlotPlan{}, err
	}
	for _, device := range requests {
		order := [...]int{0, 1, 2, 3}
		if device == diskSlotDevice {
			// Keep the classroom firmware's usual Disk ROM search order.
			order = [...]int{1, 3, 2, 0}
		}
		placed := false
		for _, sub := range order {
			if layout.Slot2[sub] == "" {
				layout.Slot2[sub] = device
				placed = true
				break
			}
		}
		if !placed && layout.Expanded {
			if sub := slices.Index(layout.Slot1[:], ""); sub >= 0 {
				layout.Slot1[sub] = device
				placed = true
			}
		}
		if !placed {
			return SlotPlan{}, &SlotCapacityError{Device: slotDeviceName(device)}
		}
	}
	return layout, nil
}

// ValidateSlots checks a saved layout against the ROMs without reallocating anything.
func (r ROMSet) ValidateSlots(saved SlotPlan) error {
	fixed, requests, err := r.slotRequirements()
	if err != nil {
		return err
	}
	if fixed.Expanded != saved.Expanded || fixed.Primary1 != saved.Primary1 {
		return localize.Errorf("saved slot 1 configuration differs from the selected cartridge or expander")
	}
	if fixed.SubROM != saved.SubROM {
		return localize.Errorf("saved Sub-ROM configuration differs from the selected firmware")
	}
	check := func(slot string, required, assigned string, available bool) error {
		if required != "" || !available {
			if required != assigned {
				return localize.Errorf("slot %s needs %q but the saved configuration contains %q",
					slot, slotDeviceName(required), slotDeviceName(assigned))
			}
		} else if assigned != "" {
			i := slices.Index(requests, assigned)
			if i < 0 {
				return localize.Errorf("slot %s contains %s in the saved configuration without a matching device",
					slot, slotDeviceName(assigned))
			}
			requests = slices.Delete(requests, i, i+1)
		}
		return nil
	}
	for i := range saved.Slot3 {
		if err := check(fmt.Sprintf("3-%d", i), fixed.Slot3[i], saved.Slot3[i], false); err != nil {
			return err
		}
	}
	for i := range saved.Slot2 {
		if err := check(fmt.Sprintf("2-%d", i), fixed.Slot2[i], saved.Slot2[i], true); err != nil {
			return err
		}
	}
	for i := range saved.Slot1 {
		if err := check(fmt.Sprintf("1-%d", i+1), fixed.Slot1[i], saved.Slot1[i], saved.Expanded); err != nil {
			return err
		}
	}
	if len(requests) != 0 {
		return localize.Errorf("the saved configuration has no slot for %s", slotDeviceName(requests[0]))
	}
	return nil
}

func (m *Memory) installSlotDevice(roms ROMSet, target *slot, device string) {
	switch device {
	case "":
	case diskSlotDevice:
		target[1] = m.physicalROM(roms.Disk, 0, ROMDisk)
	case consoleSlotDevice:
		target[1] = m.physicalROM(roms.Console, 0, ROMConsole)
	case networkServiceSlotDevice:
		target[1] = m.physicalROM(roms.NetworkService, 0, ROMNetworkService)
	case "DenYoNet":
		m.denyo = newDenYoNet(roms.DenYoNet, roms.Ethernet, roms.EthernetSockets)
		for page := range WindowCount {
			target[page] = pageDesc{kind: pageDenYoNet}
		}
	case "GR8NET":
		m.gr8 = newGR8Net(roms.GR8Net, roms.Ethernet, roms.EthernetSockets)
		target[1], target[2] = pageDesc{kind: pageGR8Net}, pageDesc{kind: pageGR8Net}
	case string(CartridgeAddonMegaRAM):
		m.installMegaRAM(target)
	default:
		if profile := SoundCartridgeProfile(device); SoundCartridgeSupported(profile) {
			image, err := NewSoundCartridge(profile)
			if err != nil {
				panic(err)
			}
			m.addonBoards = append(m.addonBoards, installCartridge(target, image))
		}
	}
}
