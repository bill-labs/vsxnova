// SPDX-License-Identifier: GPL-3.0-or-later

package firmware

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
)

const (
	netshellOriginalHash = "48199a46f90e24179342388f0beb533fe525231359ccf2d6c4c63ce607ea7d63"
	netshellMapperHash   = "89150d11d69c952f01e14e4a6357deb8b3b0de7fcd1b0499a20e57cc5eaac43e"
	netshellRAMDiskHash  = "7657b731dac7193765b17bc0d54335a79177702f4d1649fb07ccce4715449c69"
)

func netshellDigest(image []byte) string {
	hash := sha256.Sum256(image)
	return hex.EncodeToString(hash[:])
}

// SupportsNetshell identifies the Yamaha NET-SHELL revisions that share the VSX ABI.
func SupportsNetshell(image []byte) bool {
	switch netshellDigest(image) {
	case netshellOriginalHash, netshellMapperHash, netshellRAMDiskHash:
		return true
	default:
		return false
	}
}

// PatchNetshellRAMDisk relocates the pupil ROM's H: allocation vector in memory.
func PatchNetshellRAMDisk(image []byte) {
	switch netshellDigest(image) {
	case netshellOriginalHash, netshellMapperHash:
		// The old vector at F41Fh reaches NET-DRIVER's saved SP at F44Ch
		// when BDOS clears it for a large RAM disk. EC00h is above the
		// loaded system and has room for all 252 bytes of the 4 MiB vector.
		// TODO: apply this change in build-netshell.py for the next ROM release.
		const hAllocationVector = 0xe08d - 0xc200
		binary.LittleEndian.PutUint16(image[hAllocationVector:], 0xec00)
	}
}
