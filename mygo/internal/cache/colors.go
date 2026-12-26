package cache

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// colorsVersion is that of the layout of the file of cover colors. A file of
// another is not read.
const colorsVersion = 2 // 2: sampled as Flutter samples a cover

// Colors is the file of the colors taken from covers, by the path of each
// cover, as 0xAARRGGBB.
type Colors struct {
	mu   sync.RWMutex
	file string
}

// NewColors returns the colors kept in cacheDir.
func NewColors(cacheDir string) *Colors {
	return &Colors{file: filepath.Join(cacheDir, "cover_colors.json")}
}

// SetDir moves the file to cacheDir, leaving the one kept behind.
func (c *Colors) SetDir(cacheDir string) {
	c.mu.Lock()
	c.file = filepath.Join(cacheDir, "cover_colors.json")
	c.mu.Unlock()
}

type colorsFile struct {
	V       int               `json:"v"`
	Entries map[string]uint32 `json:"entries"`
}

// read verifies the file before it can be used, replaced or removed.
// The caller holds c.mu so a move cannot change the path mid-operation.
func (c *Colors) read() (map[string]uint32, error) {
	if err := checkRoot(filepath.Dir(c.file)); err != nil {
		return nil, err
	}
	if err := regular(c.file); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(c.file)
	if err != nil {
		return nil, err
	}
	var f colorsFile
	if json.Unmarshal(data, &f) != nil || f.V != colorsVersion || f.Entries == nil {
		return nil, ErrUnrecognized
	}
	delete(f.Entries, "")
	return f.Entries, nil
}

// Load returns the colors kept. A missing or damaged file has none.
func (c *Colors) Load() map[string]uint32 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	colors, _ := c.read()
	return colors
}

func (c *Colors) Size() int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if _, err := c.read(); err != nil {
		return 0
	}
	return Size(c.file)
}

func (c *Colors) Clear() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.read(); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return os.Remove(c.file)
}

// Save keeps colors in place of those kept, in one step.
func (c *Colors) Save(colors map[string]uint32) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.read(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if colors == nil {
		colors = map[string]uint32{}
	}
	data, err := json.Marshal(colorsFile{colorsVersion, colors})
	if err != nil {
		return err
	}
	return WriteFile(c.file, data)
}
