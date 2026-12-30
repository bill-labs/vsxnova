package main

import (
	"io"
	"slices"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/vsxnova/internal/localize"
)

type dosDirectoryNode struct {
	entry dosEntry
	depth int
	last  bool
}

type dosDirectoryID struct {
	device  uint64
	inode   uint64
	cluster uint32
}

func (d dosFileView) directoryRoot(location dosLocation) (dosEntry, error) {
	if strings.ContainsAny(location.name, "*?") {
		return dosEntry{}, localize.Errorf("%s: expected a directory path", location)
	}
	info, err := d.files.Stat(d.ctx, location.drive, location.name)
	if err != nil {
		return dosEntry{}, localize.Errorf("%s: %w", location, err)
	}
	if !info.IsDir() {
		return dosEntry{}, localize.Errorf("%s: not a directory", location)
	}
	return dosEntry{location, info}, nil
}

// dosDirectoryWalk visits the visible directories in sorted depth-first order.
// Each step reads one directory and leaves the shell's location alone.
type dosDirectoryWalk struct {
	view              dosFileView
	excludeAttributes diskfs.FileAttributes
	order             dosDirectoryOrder
	pending           []dosDirectoryNode
	ancestors         []dosDirectoryID
}

func walkDOSDirectories(view dosFileView, root dosEntry, excludeAttributes diskfs.FileAttributes) dosDirectoryWalk {
	walk := dosDirectoryWalk{view: view, excludeAttributes: excludeAttributes}
	if !view.excludes(root.location) {
		walk.pending = []dosDirectoryNode{{entry: root, last: true}}
	}
	return walk
}

func (w *dosDirectoryWalk) hasNext() bool { return len(w.pending) != 0 }

func (w *dosDirectoryWalk) next() (dosDirectoryNode, []dosEntry, error) {
	if !w.hasNext() {
		return dosDirectoryNode{}, nil, io.EOF
	}
	if err := w.view.ctx.Err(); err != nil {
		return dosDirectoryNode{}, nil, err
	}
	node := w.pending[len(w.pending)-1]
	w.pending = w.pending[:len(w.pending)-1]
	// A corrupt FAT entry can point back to an ancestor under a new path.
	// Use the cluster for FAT and device/inode for host directories.
	info := node.entry.info
	id := dosDirectoryID{cluster: info.FATStartCluster}
	if id.cluster == 0 && info.Inode != 0 {
		id.device, id.inode = info.Device, info.Inode
	}
	w.ancestors = w.ancestors[:node.depth]
	if id != (dosDirectoryID{}) && slices.Contains(w.ancestors, id) {
		return dosDirectoryNode{}, nil, localize.Errorf("%s: %w", node.entry.location, diskfs.ErrCorrupt)
	}
	w.ancestors = append(w.ancestors, id)
	entries, err := w.view.readDirectory(node.entry.location, w.excludeAttributes)
	if err != nil {
		return dosDirectoryNode{}, nil, err
	}
	w.order.sort(entries)
	last := true
	for i := len(entries) - 1; i >= 0; i-- {
		child := entries[i]
		if child.info.IsDir() {
			w.pending = append(w.pending, dosDirectoryNode{child, node.depth + 1, last})
			last = false
		}
	}
	return node, entries, nil
}
