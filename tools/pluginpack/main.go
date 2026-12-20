// Command pluginpack prepares a built plugin package for the Alcove of one
// system: it leaves out the sidecars of the other systems, which that Alcove
// never runs, and stores the files without compressing them.
//
//	go run ./tools/pluginpack <in.tgz> <darwin|windows> <out.tgz>
//
// Delta updates are why it does not compress: one changed line changes
// nearly all of a compressed package, so the updates carried the plugin
// whole. The result is still a gzip file, read like any other, and the
// installers and archives compress it. The same input makes the same output.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
)

const manifestName = "package/package.json"

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: pluginpack <in.tgz> <darwin|windows> <out.tgz>")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2], os.Args[3]); err != nil {
		fmt.Fprintf(os.Stderr, "pluginpack: %s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
}

func run(in, goos, out string) error {
	data, err := os.ReadFile(in)
	if err != nil {
		return err
	}
	var packed bytes.Buffer
	if err := repack(&packed, data, goos); err != nil {
		return err
	}
	return os.WriteFile(out, packed.Bytes(), 0o644)
}

// repack writes the package in tgz to w for goos.
func repack(w io.Writer, tgz []byte, goos string) error {
	manifest, drop, err := slim(tgz, goos)
	if err != nil {
		return err
	}
	gz, err := gzip.NewWriterLevel(w, gzip.NoCompression)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gz)
	err = each(tgz, func(h *tar.Header, r io.Reader) error {
		name := path.Clean(h.Name)
		if drop[name] {
			return nil
		}
		if name == manifestName {
			h.Size = int64(len(manifest))
			r = bytes.NewReader(manifest)
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		_, err := io.Copy(tw, r)
		return err
	})
	if err != nil {
		return err
	}
	return errors.Join(tw.Close(), gz.Close())
}

// slim returns the package.json for goos and the files to leave out: the
// sidecars of other systems that nothing else in package.json names.
func slim(tgz []byte, goos string) ([]byte, map[string]bool, error) {
	var raw []byte
	err := each(tgz, func(h *tar.Header, r io.Reader) (err error) {
		if path.Clean(h.Name) == manifestName {
			raw, err = io.ReadAll(r)
		}
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	if raw == nil {
		return nil, nil, errors.New("no " + manifestName)
	}
	var manifest, alcove map[string]json.RawMessage
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal(manifest["alcove"], &alcove); err != nil {
		return nil, nil, fmt.Errorf("alcove: %w", err)
	}
	var sidecar map[string]string
	if s, ok := alcove["sidecar"]; ok {
		if err := json.Unmarshal(s, &sidecar); err != nil {
			return nil, nil, fmt.Errorf("alcove.sidecar: %w", err)
		}
	}
	// No program, or a script that every system runs.
	if len(sidecar) == 0 || sidecar["node"] != "" {
		return raw, nil, nil
	}
	own, ok := sidecar[goos]
	if !ok {
		return nil, nil, fmt.Errorf("no sidecar for %s", goos)
	}
	if alcove["sidecar"], err = json.Marshal(map[string]string{goos: own}); err != nil {
		return nil, nil, err
	}
	if manifest["alcove"], err = json.Marshal(alcove); err != nil {
		return nil, nil, err
	}
	slimmed, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	drop := map[string]bool{}
	for _, rel := range sidecar {
		if !bytes.Contains(slimmed, []byte(path.Clean(rel))) {
			drop[path.Join("package", rel)] = true
		}
	}
	return append(slimmed, '\n'), drop, nil
}

// each calls f for the entries of tgz.
func each(tgz []byte, f func(*tar.Header, io.Reader) error) error {
	gz, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			_, err = io.Copy(io.Discard, gz) // checks the sum at the end
			return err
		}
		if err != nil {
			return err
		}
		if err := f(h, tr); err != nil {
			return fmt.Errorf("%s: %w", h.Name, err)
		}
	}
}
