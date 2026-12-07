// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// Output is what exporters write their objects to.
type Output interface {
	// Put stores everything read from r under name (a slash-separated path
	// relative to the export root). If r returns an error, the object is
	// discarded and the error returned.
	Put(ctx context.Context, name string, r io.Reader) (ObjectInfo, error)
}

// store writes objects to a local directory and/or S3:
//   - local only: objects are written to files.
//   - local + S3: objects are written to files; Flush uploads them afterwards,
//     so that S3 problems never affect the local copy nor slow down streams
//     coming from the metrics instance.
//   - S3 only: objects are streamed straight into S3.
type store struct {
	localRoot string
	s3Root    *S3Location
	s3        s3API

	mut     sync.Mutex
	objects map[string]*ObjectInfo
}

func newStore(localRoot string, s3Root *S3Location, client s3API) *store {
	return &store{
		localRoot: localRoot,
		s3Root:    s3Root,
		s3:        client,
		objects:   map[string]*ObjectInfo{},
	}
}

// roots returns the root of the export in every destination.
func (s *store) roots() map[string]string {
	roots := map[string]string{}
	if s.localRoot != "" {
		roots[DestLocal] = s.localRoot
	}
	if s.s3Root != nil {
		roots[DestS3] = s.s3Root.String()
	}
	return roots
}

func (s *store) destinations() []string {
	var dests []string
	if s.localRoot != "" {
		dests = append(dests, DestLocal)
	}
	if s.s3Root != nil {
		dests = append(dests, DestS3)
	}
	return dests
}

func validateObjectName(name string) error {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "..") || strings.Contains(name, "\\") {
		return fmt.Errorf("invalid object name %q", name)
	}
	return nil
}

func (s *store) Put(ctx context.Context, name string, r io.Reader) (ObjectInfo, error) {
	if err := validateObjectName(name); err != nil {
		return ObjectInfo{}, err
	}

	hasher := sha256.New()
	counter := &countingWriter{}
	tee := io.TeeReader(r, io.MultiWriter(hasher, counter))

	info := ObjectInfo{Name: name, Destinations: map[string]string{}}

	var err error
	switch {
	case s.localRoot != "":
		err = writeLocalFile(filepath.Join(s.localRoot, filepath.FromSlash(name)), tee)
		if err == nil {
			info.Destinations[DestLocal] = StatusOK
			if s.s3Root != nil {
				info.Destinations[DestS3] = "pending"
			}
		}
	case s.s3Root != nil:
		err = uploadStream(ctx, s.s3, s.s3Root.Bucket, s.s3Root.Key(name), tee)
		if err == nil {
			info.Destinations[DestS3] = StatusOK
		}
	default:
		err = errors.New("no export destination configured")
	}
	if err != nil {
		return ObjectInfo{}, fmt.Errorf("failed to store %q: %w", name, err)
	}

	info.Size = counter.n
	info.SHA256 = hex.EncodeToString(hasher.Sum(nil))

	s.mut.Lock()
	s.objects[name] = &info
	s.mut.Unlock()

	return info, nil
}

// putBytes is a convenience wrapper around Put.
func putBytes(ctx context.Context, out Output, name string, data []byte) error {
	_, err := out.Put(ctx, name, bytes.NewReader(data))
	return err
}

// adopt registers objects of a previous export (used by --resume).
func (s *store) adopt(objects map[string]*ObjectInfo) {
	s.mut.Lock()
	defer s.mut.Unlock()
	for name, obj := range objects {
		cp := *obj
		cp.Destinations = map[string]string{}
		for k, v := range obj.Destinations {
			cp.Destinations[k] = v
		}
		s.objects[name] = &cp
	}
}

// Flush uploads to S3 every local object not yet stored there. It returns the
// names of the objects that failed to upload.
func (s *store) Flush(ctx context.Context) []string {
	if s.localRoot == "" || s.s3Root == nil {
		return nil
	}

	s.mut.Lock()
	var pending []*ObjectInfo
	for _, obj := range s.objects {
		if obj.OKIn(DestLocal) && !obj.OKIn(DestS3) {
			pending = append(pending, obj)
		}
	}
	s.mut.Unlock()

	sort.Slice(pending, func(i, j int) bool { return pending[i].Name < pending[j].Name })

	var (
		wg     sync.WaitGroup
		sem    = make(chan struct{}, 4)
		failMu sync.Mutex
		failed []string
	)
	for _, obj := range pending {
		wg.Add(1)
		sem <- struct{}{}
		go func(obj *ObjectInfo) {
			defer wg.Done()
			defer func() { <-sem }()
			localPath := filepath.Join(s.localRoot, filepath.FromSlash(obj.Name))
			err := uploadFile(ctx, s.s3, s.s3Root.Bucket, s.s3Root.Key(obj.Name), localPath)
			status := StatusOK
			if err != nil {
				status = err.Error()
				mlog.Warn("failed to upload object to S3", mlog.String("object", obj.Name), mlog.Err(err))
				failMu.Lock()
				failed = append(failed, obj.Name)
				failMu.Unlock()
			} else {
				mlog.Info("uploaded object to S3", mlog.String("object", obj.Name))
			}
			s.mut.Lock()
			obj.Destinations[DestS3] = status
			s.mut.Unlock()
		}(obj)
	}
	wg.Wait()
	sort.Strings(failed)
	return failed
}

// snapshot returns a copy of the object registry.
func (s *store) snapshot() map[string]*ObjectInfo {
	s.mut.Lock()
	defer s.mut.Unlock()
	out := make(map[string]*ObjectInfo, len(s.objects))
	for name, obj := range s.objects {
		cp := *obj
		cp.Destinations = map[string]string{}
		for k, v := range obj.Destinations {
			cp.Destinations[k] = v
		}
		out[name] = &cp
	}
	return out
}

// writeManifest writes the manifest to every destination, after all other objects.
func (s *store) writeManifest(ctx context.Context, data []byte) error {
	return s.writeNamed(ctx, ManifestName, data)
}

// writeNamed writes an untracked object (a manifest) to every destination.
func (s *store) writeNamed(ctx context.Context, name string, data []byte) error {
	var errs []error
	if s.localRoot != "" {
		if err := writeLocalFile(filepath.Join(s.localRoot, name), bytes.NewReader(data)); err != nil {
			errs = append(errs, fmt.Errorf("local: %w", err))
		}
	}
	if s.s3Root != nil {
		if err := uploadStream(ctx, s.s3, s.s3Root.Bucket, s.s3Root.Key(name), bytes.NewReader(data)); err != nil {
			errs = append(errs, fmt.Errorf("s3: %w", err))
		}
	}
	return errors.Join(errs...)
}

// writeLocalFile writes r to path atomically (via a temporary file).
func writeLocalFile(path string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".partial"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

type countingWriter struct{ n int64 }

func (c *countingWriter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

// prefixedOutput writes objects under a name prefix.
type prefixedOutput struct {
	out    Output
	prefix string
}

func (p prefixedOutput) Put(ctx context.Context, name string, r io.Reader) (ObjectInfo, error) {
	return p.out.Put(ctx, p.prefix+"/"+name, r)
}

// recordingOutput records the names of the objects a component writes.
type recordingOutput struct {
	out   Output
	mut   sync.Mutex
	names []string
}

func (r *recordingOutput) Put(ctx context.Context, name string, rd io.Reader) (ObjectInfo, error) {
	info, err := r.out.Put(ctx, name, rd)
	if err == nil {
		r.mut.Lock()
		r.names = append(r.names, name)
		r.mut.Unlock()
	}
	return info, err
}

func (r *recordingOutput) objects() []string {
	r.mut.Lock()
	defer r.mut.Unlock()
	out := append([]string(nil), r.names...)
	sort.Strings(out)
	return out
}
