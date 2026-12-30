package dos2

import (
	"bytes"
	"context"
	"path"
	"strings"

	"go.one-one.info/dos83"
	"go.one-one.info/oem"
	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
)

func (f *Files) normalizePath(raw []byte) (string, error) {
	decoded, err := f.codec.Decode(raw)
	if err != nil {
		return "", InvalidFilename
	}
	text := strings.ReplaceAll(string(decoded), "\\", "/")
	parts := strings.Split(text, "/")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			continue
		}
		name, err := f.gen.Parse(part)
		if err != nil {
			return "", InvalidFilename
		}
		parts[i], err = f.gen.Display(name)
		if err != nil {
			return "", InvalidFilename
		}
	}
	return strings.Join(parts, "/"), nil
}

func (f *Files) DirectoryBytes(drive int) ([]byte, error) {
	if !f.fs.Available(drive) {
		return nil, InvalidDrive
	}
	return f.physicalDirectoryBytes(f.fs.PhysicalDrive(drive))
}

func (f *Files) physicalDirectoryBytes(drive int) ([]byte, error) {
	dir, ok := f.current.Directory(drive)
	if !ok {
		return nil, InvalidDrive
	}
	relative := strings.ReplaceAll(strings.TrimPrefix(dir, "/"), "/", `\`)
	encoded, err := f.codec.Encode([]byte(relative))
	if err != nil {
		return nil, InvalidFilename
	}
	if len(encoded) > 63 {
		return nil, PathTooLong
	}
	return encoded, nil
}

func (f *Files) ResolvePath(selected byte, raw []byte, directory bool) (int, string, error) {
	drive := int(selected)
	if len(raw) >= 2 && raw[1] == ':' {
		letter := raw[0]
		if letter >= 'a' && letter <= 'z' {
			letter -= 32
		}
		drive = int(letter) - 'A'
		raw = raw[2:]
	}
	dir, err := f.DirectoryBytes(drive)
	if err != nil {
		return 0, "", err
	}
	if len(raw) == 0 && !directory {
		return 0, "", InvalidFilename
	}
	if !directory {
		if _, device := DeviceName(string(raw)); device {
			raw = bytes.TrimSuffix(raw, []byte{':'})
		}
	}
	name, err := f.normalizePath(raw)
	if err != nil {
		return 0, "", err
	}
	current, err := f.normalizePath(dir)
	if err != nil {
		return 0, "", diskfs.ErrCorrupt
	}
	resolved, err := dosfs.Resolve("/"+current, name)
	if err != nil {
		return 0, "", InvalidPath
	}
	encoded, err := f.codec.Encode([]byte(strings.TrimPrefix(resolved, "/")))
	if err != nil {
		return 0, "", InvalidFilename
	}
	if len(encoded) > 63 {
		return 0, "", PathTooLong
	}
	return drive, resolved, nil
}

// SearchPattern is the 8.3 pattern grammar, using the shared OEM
// normalizer. A terminal star fills its field with '?'; it is not glob syntax.
func (f *Files) SearchPattern(raw []byte) (dos83.Name, error) {
	return searchPattern(f.gen, raw)
}

func searchPattern(gen *dos83.Generator, raw []byte) (dos83.Name, error) {
	if len(raw) == 0 {
		raw = []byte("*.*")
	}
	if bytes.Equal(raw, []byte(".")) || bytes.Equal(raw, []byte("..")) {
		return directoryAlias(gen, string(raw))
	}
	parts := bytes.Split(raw, []byte{'.'})
	if len(parts) > 2 || len(parts[0]) == 0 {
		return dos83.Name{}, InvalidFilename
	}
	var name dos83.Name
	for i := range name {
		name[i] = ' '
	}
	for field, part := range parts {
		base, limit := 0, 8
		if field == 1 {
			base, limit = 8, 3
		}
		if len(part) > limit {
			return dos83.Name{}, InvalidFilename
		}
		for i, v := range part {
			if v == '*' {
				if i != len(part)-1 {
					return dos83.Name{}, InvalidFilename
				}
				for j := i; j < limit; j++ {
					name[base+j] = '?'
				}
				break
			}
			name[base+i] = v
		}
	}
	check := name
	for i, v := range check {
		if v == '?' {
			check[i] = 'A'
		}
	}
	check, err := gen.Normalize(check)
	if err != nil {
		return dos83.Name{}, InvalidFilename
	}
	for i, v := range name {
		if v == '?' {
			check[i] = '?'
		}
	}
	return check, nil
}

// HasFile checks a resolved DOS name using the command processor's wildcard
// rules. It leaves the guest's search cursors and file handles untouched.
func HasFile(ctx context.Context, files *dosfs.Files, drive int, name string) (bool, error) {
	mask := path.Base(name)
	if !strings.ContainsAny(mask, "*?") {
		info, err := files.Stat(ctx, drive, name)
		return info.Type&diskfs.TypeRegular != 0, err
	}
	codec, err := oem.Lookup(files.Codepage())
	if err != nil {
		return false, err
	}
	raw, err := codec.Encode([]byte(mask))
	if err != nil {
		return false, InvalidFilename
	}
	gen, err := dos83.New(files.Codepage())
	if err != nil {
		return false, err
	}
	// The command processor ignores the rest of a field after a star
	// or once all positions in the 8.3 field have been filled.
	base, ext, _ := bytes.Cut(raw, []byte("."))
	limitField := func(field []byte, width int) []byte {
		field = field[:min(len(field), width)]
		if at := bytes.IndexByte(field, '*'); at >= 0 {
			field = field[:at+1]
		}
		return field
	}
	raw = bytes.Join([][]byte{limitField(base, 8), limitField(ext, 3)}, []byte("."))
	pattern, err := searchPattern(gen, raw)
	if err != nil {
		return false, err
	}
	parent := path.Dir(name)
	info, err := files.Stat(ctx, drive, parent)
	if err != nil || !info.IsDir() {
		return false, err
	}
	entries, err := files.ReadDir(ctx, drive, parent)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.Info.Type&diskfs.TypeRegular == 0 {
			continue
		}
		alias, err := gen.Parse(entry.Name)
		if err != nil {
			return false, err
		}
		if matchesSearchPattern(pattern, alias) {
			return true, nil
		}
	}
	return false, nil
}

func (f *Files) ResolveSearch(selected byte, raw []byte) (int, string, dos83.Name, error) {
	start := 0
	if len(raw) >= 2 && raw[1] == ':' {
		start = 2
	}
	last := bytes.LastIndexAny(raw[start:], "/\\") + start
	if last < start {
		last = start - 1
	}
	drive, dir, err := f.ResolvePath(selected, raw[:last+1], true)
	if err != nil {
		return 0, "", dos83.Name{}, err
	}
	pattern, err := f.SearchPattern(raw[last+1:])
	if err == nil {
		encoded, encodeErr := f.codec.Encode([]byte(dir))
		if encodeErr != nil {
			return 0, "", dos83.Name{}, InvalidFilename
		}
		prefix := len(bytes.TrimPrefix(encoded, []byte{'/'}))
		if prefix != 0 {
			prefix++ // directory separator
		}
		if prefix+len(raw[last+1:]) > 63 {
			return 0, "", dos83.Name{}, PathTooLong
		}
	}
	return drive, dir, pattern, err
}
