//go:build msxqt

package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"go.one-one.info/vsxnova/internal/localize"
)

const qtROMRelease = "v0.1.0-alpha.1"
const qtROMReleaseURL = "https://github.com/bill-labs/vsxnova-roms/archive/refs/tags/" + qtROMRelease + ".zip"
const qtROMReleaseSHA256 = "289a46b8355e01cbdb87738a96c39962882f1e1b311a26e6a9d6f4ce60c6a970"
const qtROMReleaseSize = 3092851

// These optional devices can resolve their files automatically from the pinned release.
func qtCollectionField(key string) bool {
	switch key {
	case "fs-ca1-rom", "sfg-01-rom", "sfg-05-rom", "moonsound-rom", "opna-rom":
		return true
	}
	return false
}

type qtROMDownloadResult struct {
	path string
	err  error
}
type qtROMDownloadJob struct {
	cancel   context.CancelFunc
	done     chan qtROMDownloadResult
	progress atomic.Int64
	choice   string
	profile  *qtProfile
}
type qtProgressWriter struct{ n *atomic.Int64 }

func (w qtProgressWriter) Write(p []byte) (int, error) { w.n.Add(int64(len(p))); return len(p), nil }

// A settings download is staged in the folder field. Machine downloads
// must also satisfy the selected hardware before the user can confirm it.
func (d *qtDesktop) startROMDownload(choice, url string) (map[string]any, error) {
	if d.romDownload != nil {
		return nil, localize.New("ROM download is already running.")
	}
	if d.defaultROMDirectory == "" {
		return nil, localize.New("Default ROM directory is unavailable.")
	}
	job := &qtROMDownloadJob{done: make(chan qtROMDownloadResult, 1), choice: choice}
	validate, err := d.romValidator(job)
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(d.defaultROMDirectory)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	job.cancel = cancel
	d.romDownload = job
	go func() {
		path, err := qtInstallROMArchive(ctx, http.DefaultClient, url, qtROMReleaseSHA256, parent, &job.progress, validate)
		job.done <- qtROMDownloadResult{path, err}
	}()
	return map[string]any{"Pending": true, "Total": qtROMReleaseSize}, nil
}

// Capture the proposal on the UI thread. The worker only modifies its private
// copy, which is published after receiving the completion notification.
func (d *qtDesktop) romValidator(job *qtROMDownloadJob) (func(string) error, error) {
	if job.choice == "" {
		if d.settingsDraft == nil {
			return nil, localize.New("The settings proposal is no longer available.")
		}
		return func(root string) error {
			_, err := os.Stat(filepath.Join(root, "disk", "disk.rom"))
			return err
		}, nil
	}
	option, err := d.compatibilityChoice(job.choice)
	if err != nil {
		return nil, err
	}
	if option.ROM == nil || !option.ROM.Collection {
		return nil, localize.New("ROM collection is not required.")
	}
	p := option.profile
	p.Values = maps.Clone(p.Values)
	key, locale, firmware := d.compatibility.key, d.locale, option.ROM.Key
	return func(root string) error {
		p.romRoot = root
		if firmware != qtROMDirectoryKey {
			delete(p.Values, firmware)
			if _, found := p.romSource(firmware); found == "" {
				return fmt.Errorf("required ROM is missing: %s", firmware)
			}
		}
		opts, err := p.compatibilityOptions(locale)
		if err != nil {
			return err
		}
		requirement, err := p.configureSlots(opts, key != "expand-slot1")
		if err != nil {
			return err
		}
		if requirement != nil {
			return fmt.Errorf("required ROM is missing: %s", requirement.Path)
		}
		job.profile = &p
		return nil
	}, nil
}

func (d *qtDesktop) cancelROMDownload() {
	if job := d.romDownload; job != nil {
		d.romDownload = nil
		job.cancel()
		go func() {
			result := <-job.done
			if result.err == nil {
				_ = os.RemoveAll(result.path)
			}
		}()
	}
}

func (d *qtDesktop) romDownloadResult() (map[string]any, error) {
	job := d.romDownload
	if job == nil {
		return nil, localize.New("ROM download is not running.")
	}
	select {
	case result := <-job.done:
		d.romDownload = nil
		job.cancel()
		if result.err != nil {
			return nil, localize.Errorf("Could not download ROM collection: %s", result.err)
		}
		if job.choice == "" {
			return map[string]any{"ROMDirectory": result.path}, nil
		}
		option, err := d.compatibilityChoice(job.choice)
		if err != nil {
			_ = os.RemoveAll(result.path)
			return nil, err
		}
		option.profile, option.ROM = *job.profile, nil
		option.Changes = d.draft.compatibilityChanges(option.profile, d.compatibility.key)
		return map[string]any{"Compatibility": d.compatibility.options}, nil
	default:
		return map[string]any{"Pending": true, "Bytes": job.progress.Load(), "Total": qtROMReleaseSize}, nil
	}
}

// The archive is verified before extraction; only a fully validated directory is returned.
func qtInstallROMArchive(ctx context.Context, client *http.Client, url, digest, parent string, progress *atomic.Int64, validate func(string) error) (result string, err error) {
	if err = os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	root, err := os.MkdirTemp(parent, "ROMs-"+qtROMRelease+"-")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(root)
		}
	}()
	archive := filepath.Join(root, ".download.zip")
	f, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		f.Close()
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		f.Close()
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		f.Close()
		return "", fmt.Errorf("HTTP %s", resp.Status)
	}
	hash := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, hash, qtProgressWriter{progress}), io.LimitReader(resp.Body, 8<<20+1))
	bodyErr := resp.Body.Close()
	closeErr := f.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if bodyErr != nil {
		return "", bodyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if n > 8<<20 {
		return "", errors.New("ROM archive is too large")
	}
	if hex.EncodeToString(hash.Sum(nil)) != digest {
		return "", errors.New("ROM archive checksum mismatch")
	}
	z, err := zip.OpenReader(archive)
	if err != nil {
		return "", err
	}
	defer z.Close()
	if len(z.File) > 1000 {
		return "", errors.New("too many archive entries")
	}
	var total uint64
	prefix := "vsxnova-roms-" + strings.TrimPrefix(qtROMRelease, "v") + "/"
	for _, entry := range z.File {
		if err = ctx.Err(); err != nil {
			return "", err
		}
		if entry.Name == prefix {
			continue
		}
		if !strings.HasPrefix(entry.Name, prefix) {
			return "", errors.New("unexpected archive root")
		}
		name := strings.TrimPrefix(entry.Name, prefix)
		name = strings.TrimSuffix(name, "/")
		if !fs.ValidPath(name) || strings.Contains(name, "\\") || !filepath.IsLocal(filepath.FromSlash(name)) {
			return "", errors.New("invalid archive path")
		}
		target := filepath.Join(root, filepath.FromSlash(name))
		if entry.FileInfo().IsDir() {
			if err = os.MkdirAll(target, 0700); err != nil {
				return "", err
			}
			continue
		}
		if !entry.Mode().IsRegular() {
			return "", errors.New("unsupported archive entry")
		}
		total += entry.UncompressedSize64
		if total > 64<<20 {
			return "", errors.New("unpacked ROM archive is too large")
		}
		if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return "", err
		}
		in, e := entry.Open()
		if e != nil {
			return "", e
		}
		out, e := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			in.Close()
			return "", e
		}
		_, e = io.Copy(out, io.LimitReader(in, int64(entry.UncompressedSize64)+1))
		ie := in.Close()
		oe := out.Close()
		if e != nil {
			return "", e
		}
		if ie != nil {
			return "", ie
		}
		if oe != nil {
			return "", oe
		}
	}
	if err = os.Remove(archive); err != nil {
		return "", err
	}
	if err = validate(root); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	return root, nil
}
