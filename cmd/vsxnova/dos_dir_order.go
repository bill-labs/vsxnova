package main

import (
	"cmp"
	"go.one-one.info/vsxnova/internal/localize"
	"path"
	"slices"
	"strings"
)

const dosDirectoryOrderKeys = "ADEGNRSTZ"

type dosDirectorySortKey struct {
	field   rune
	reverse bool
}

type dosDirectoryOrder struct {
	keys    []dosDirectorySortKey
	reverse bool
}

func dosDirectoryOptions(args []string, allowed string) ([]string, map[string]bool, dosDirectoryOrder, error) {
	var plain []string
	var order dosDirectoryOrder
	for _, arg := range args {
		upper := strings.ToUpper(arg)
		keys, hasOrder := strings.CutPrefix(upper, "/O:")
		if !hasOrder {
			keys, hasOrder = strings.CutPrefix(upper, "/O")
			hasOrder = hasOrder && strings.IndexFunc(keys, func(c rune) bool {
				return c != '-' && !strings.ContainsRune(dosDirectoryOrderKeys, c)
			}) < 0
		}
		if !hasOrder {
			plain = append(plain, arg)
			continue
		}
		var err error
		order, err = parseDOSDirectoryOrder(keys)
		if err != nil {
			return nil, nil, dosDirectoryOrder{}, err
		}
	}
	words, flags, err := dosFileOptions(plain, allowed)
	return words, flags, order, err
}

func parseDOSDirectoryOrder(spec string) (dosDirectoryOrder, error) {
	var order dosDirectoryOrder
	switch spec {
	case "", "R":
		order.reverse = spec == "R"
		spec = "GN"
	case "-":
		spec = "G-N"
	case "A":
		spec = "GA"
	}
	descending := false
	for _, field := range spec {
		switch {
		case field == '-' && !descending:
			descending = true
		case field == 'R' && !descending:
			order.reverse = true
		case field != 'R' && strings.ContainsRune(dosDirectoryOrderKeys, field):
			order.keys = append(order.keys, dosDirectorySortKey{field, descending})
			descending = false
		default:
			return dosDirectoryOrder{}, localize.Errorf("Invalid DIR sort order /O:%s", spec)
		}
	}
	if descending {
		return dosDirectoryOrder{}, localize.Errorf("Invalid DIR sort order /O:%s", spec)
	}
	return order, nil
}

func (order dosDirectoryOrder) sort(entries []dosEntry) {
	if len(order.keys) == 0 || len(entries) < 2 {
		return
	}
	slices.SortStableFunc(entries, func(a, b dosEntry) int {
		nameA := strings.ToUpper(path.Base(a.location.name))
		nameB := strings.ToUpper(path.Base(b.location.name))
		stemA, extA, _ := strings.Cut(nameA, ".")
		stemB, extB, _ := strings.Cut(nameB, ".")
		for _, key := range order.keys {
			var result int
			switch key.field {
			case 'A':
				result = strings.Compare(stemA, stemB)
			case 'N':
				result = compareDOSNaturalName(stemA, stemB)
			case 'E':
				result = compareDOSNaturalName(extA, extB)
			case 'D', 'T':
				result = a.info.ModTime.Compare(b.info.ModTime)
			case 'S', 'Z':
				result = cmp.Compare(dosDirectoryEntrySize(a), dosDirectoryEntrySize(b))
			case 'G':
				if a.info.IsDir() != b.info.IsDir() {
					result = 1
					if a.info.IsDir() {
						result = -1
					}
				}
			}
			if result != 0 {
				return reverseDOSDirectoryOrder(result, key.reverse != order.reverse)
			}
		}
		last := order.keys[len(order.keys)-1]
		compareName := compareDOSNaturalName
		if last.field == 'A' {
			compareName = strings.Compare
		}
		result := compareName(stemA, stemB)
		if result == 0 {
			result = compareName(extA, extB)
		}
		if result == 0 {
			result = strings.Compare(nameA, nameB)
		}
		return reverseDOSDirectoryOrder(result, last.reverse != order.reverse)
	})
}

func dosDirectoryEntrySize(entry dosEntry) uint64 {
	if entry.info.IsDir() {
		return 0
	}
	return entry.info.Size
}

func reverseDOSDirectoryOrder(result int, reverse bool) int {
	if reverse {
		return -result
	}
	return result
}

// Compare digit runs by magnitude without converting them to machine integers.
func compareDOSNaturalName(a, b string) int {
	for len(a) != 0 && len(b) != 0 {
		if dosDecimalDigit(a[0]) && dosDecimalDigit(b[0]) {
			endA, endB := dosDigitRun(a), dosDigitRun(b)
			digitsA := strings.TrimLeft(a[:endA], "0")
			digitsB := strings.TrimLeft(b[:endB], "0")
			if length := cmp.Compare(len(digitsA), len(digitsB)); length != 0 {
				return length
			}
			if result := strings.Compare(digitsA, digitsB); result != 0 {
				return result
			}
			a, b = a[endA:], b[endB:]
			continue
		}
		if result := cmp.Compare(a[0], b[0]); result != 0 {
			return result
		}
		a, b = a[1:], b[1:]
	}
	return cmp.Compare(len(a), len(b))
}

func dosDigitRun(text string) int {
	for i := range len(text) {
		if !dosDecimalDigit(text[i]) {
			return i
		}
	}
	return len(text)
}
