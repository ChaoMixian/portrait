// Package plugin implements the network application runtime. It never imports
// a built-in implementation; the app composition root supplies package bytes.
package plugin

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
)

const Protocol = 1
const MaxPackage = 32 << 20

var validID = regexp.MustCompile("^[a-z][a-z0-9.-]{0,63}$")
var validDigest = regexp.MustCompile("^[a-f0-9]{64}$")

type Manifest struct {
	Titles        map[string]string `json:"titles,omitempty"`
	Description   string            `json:"description,omitempty"`
	Descriptions  map[string]string `json:"descriptions,omitempty"`
	ConfigSchema  *ConfigSchema     `json:"configSchema,omitempty"`
	Requires      []string          `json:"requires,omitempty"`
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Version       string            `json:"version"`
	Build         int64             `json:"build"`
	API           int               `json:"api"`
	Entry         string            `json:"entry,omitempty"`
	Page          string            `json:"page,omitempty"`
	OS            []string          `json:"os,omitempty"`
	Arch          []string          `json:"arch,omitempty"`
	Permissions   []string          `json:"permissions,omitempty"`
	ResourceTypes []string          `json:"resourceTypes,omitempty"`
}
type Package struct {
	Manifest Manifest `json:"manifest"`
	Digest   string   `json:"digest"`
	Root     string   `json:"-"`
}

func safePath(p string) bool {
	if p == "" || !fs.ValidPath(p) || strings.ContainsAny(p, "\\:") || p == "." {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if len(part) > 240 || strings.TrimRight(part, ". ") != part {
			return false
		}
		base := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		switch base {
		case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
			return false
		}
	}
	return true
}
func (m Manifest) Validate() error {
	if !validID.MatchString(m.ID) || !safePath(m.ID) || m.Name == "" || len(m.Name) > 128 || m.Version == "" || len(m.Version) > 64 || m.API != Protocol {
		return errors.New("invalid manifest identity or incompatible API")
	}
	if m.Build < 1 || m.Build > 2_147_483_647 {
		return errors.New("build must be between 1 and 2147483647")
	}
	if m.Entry == "" && m.Page == "" {
		return errors.New("plugin needs an entry or page")
	}
	if m.Entry != "" && !safePath(m.Entry) || m.Page != "" && !safePath(m.Page) {
		return errors.New("entry/page must be a package-relative path")
	}
	for _, p := range m.Permissions {
		if p != "resources:read" && p != "resources:invoke" {
			return fmt.Errorf("unknown permission %q", p)
		}
	}
	if m.ConfigSchema != nil {
		if len(m.ConfigSchema.Properties) > 128 {
			return errors.New("too many configuration properties")
		}
		for _, p := range m.ConfigSchema.Properties {
			if p.Type != "integer" && p.Type != "number" && p.Type != "string" && p.Type != "boolean" {
				return errors.New("unsupported config property type")
			}
			if p.Minimum != nil && p.Maximum != nil && *p.Minimum > *p.Maximum {
				return errors.New("invalid configuration range")
			}
			if len(p.Default) > 0 {
				if err := p.validate(p.Default); err != nil {
					return err
				}
			}
		}
	}
	for _, id := range m.Requires {
		if !validID.MatchString(id) || id == m.ID {
			return errors.New("invalid local dependency")
		}
	}
	for _, t := range m.ResourceTypes {
		if !validID.MatchString(t) {
			return errors.New("invalid resource type")
		}
	}
	return nil
}
func (m Manifest) Supported() bool {
	return (len(m.OS) == 0 || slices.Contains(m.OS, runtime.GOOS)) && (len(m.Arch) == 0 || slices.Contains(m.Arch, runtime.GOARCH))
}
func Sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

type Packages struct {
	root string
	mu   sync.Mutex
}

func OpenPackages(root string) (*Packages, error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	return &Packages{root: root}, nil
}

// Install validates the complete archive before atomically exposing immutable code.
func (s *Packages) Install(raw []byte) (Package, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(raw) > MaxPackage {
		return Package{}, errors.New("package too large")
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return Package{}, err
	}
	if len(zr.File) > 2048 {
		return Package{}, errors.New("too many package files")
	}
	files := map[string][]byte{}
	modes := map[string]os.FileMode{}
	folded := map[string]bool{}
	total := 0
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !safePath(f.Name) || f.Mode()&os.ModeType != 0 {
			return Package{}, errors.New("unsafe package path or special file")
		}
		if folded[strings.ToLower(f.Name)] {
			return Package{}, errors.New("case-insensitive package path collision")
		}
		folded[strings.ToLower(f.Name)] = true
		if _, ok := files[f.Name]; ok {
			return Package{}, errors.New("duplicate package path")
		}
		r, e := f.Open()
		if e != nil {
			return Package{}, e
		}
		b, e := io.ReadAll(io.LimitReader(r, MaxPackage+1))
		r.Close()
		if e != nil {
			return Package{}, e
		}
		total += len(b)
		if total > MaxPackage {
			return Package{}, errors.New("expanded package too large")
		}
		files[f.Name] = b
		modes[f.Name] = 0600
		if f.Mode()&0111 != 0 {
			modes[f.Name] = 0700
		}
	}
	var m Manifest
	if err = json.Unmarshal(files["portrait.plugin.json"], &m); err != nil {
		return Package{}, err
	}
	if err = m.Validate(); err != nil {
		return Package{}, err
	}
	for _, p := range []string{m.Entry, m.Page} {
		if p != "" {
			if _, ok := files[p]; !ok {
				return Package{}, fmt.Errorf("missing entry %s", p)
			}
		}
	}
	digest := Sum(raw)
	root := filepath.Join(s.root, digest)
	pkg := Package{m, digest, root}
	if _, e := os.Stat(root); e == nil {
		return pkg, nil
	}
	tmp, err := os.MkdirTemp(s.root, ".stage-")
	if err != nil {
		return Package{}, err
	}
	defer os.RemoveAll(tmp)
	for n, b := range files {
		p := filepath.Join(tmp, filepath.FromSlash(n))
		if err = os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			return Package{}, err
		}
		if err = os.WriteFile(p, b, modes[n]); err != nil {
			return Package{}, err
		}
	}
	if err = os.WriteFile(filepath.Join(tmp, ".portrait-package.zip"), raw, 0600); err != nil {
		return Package{}, err
	}
	if err = os.Rename(tmp, root); err != nil {
		return Package{}, err
	}
	return pkg, nil
}
func (s *Packages) Get(digest string) (Package, error) {
	if !validDigest.MatchString(digest) {
		return Package{}, errors.New("invalid digest")
	}
	root := filepath.Join(s.root, digest)
	b, err := os.ReadFile(filepath.Join(root, "portrait.plugin.json"))
	if err != nil {
		return Package{}, err
	}
	var m Manifest
	if err = json.Unmarshal(b, &m); err != nil {
		return Package{}, err
	}
	if err = m.Validate(); err != nil {
		return Package{}, err
	}
	return Package{m, digest, root}, nil
}
func (s *Packages) Bytes(digest string) ([]byte, error) {
	p, err := s.Get(digest)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(p.Root, ".portrait-package.zip"))
}
func (s *Packages) List() []Package {
	entries, _ := os.ReadDir(s.root)
	out := []Package{}
	for _, e := range entries {
		if p, err := s.Get(e.Name()); err == nil {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Manifest.ID == out[j].Manifest.ID {
			if out[i].Manifest.Build != out[j].Manifest.Build {
				return out[i].Manifest.Build < out[j].Manifest.Build
			}
			return out[i].Manifest.Version < out[j].Manifest.Version
		}
		return out[i].Manifest.ID < out[j].Manifest.ID
	})
	return out
}

// Archive uses a deterministic file order and timestamp for content addressing.
func Archive(files map[string][]byte) ([]byte, error) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if !safePath(n) {
			return nil, errors.New("invalid archive path")
		}
		w, err := z.Create(n)
		if err != nil {
			return nil, err
		}
		if _, err = w.Write(files[n]); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
func (s *Packages) Asset(digest, name string) ([]byte, error) {
	p, err := s.Get(digest)
	if err != nil {
		return nil, err
	}
	// Only the declared page's subtree is public; backend code and package metadata aren't.
	base := path.Dir(p.Manifest.Page)
	if p.Manifest.Page == "" || !safePath(name) || name != p.Manifest.Page && (base == "." || !strings.HasPrefix(name, base+"/")) {
		return nil, errors.New("asset outside page directory")
	}
	return os.ReadFile(filepath.Join(p.Root, filepath.FromSlash(name)))
}
