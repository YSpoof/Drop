package config

import "maps"

// The limits of the values that the desktop app stores for its page.
const (
	MaxPageValues     = 32
	MaxPageKeyBytes   = 64
	MaxPageValueBytes = 1024
)

// Desktop holds the values that belong to the desktop app alone. It counts its
// starts and its donation reminder like the command-line client, apart from it.
type Desktop struct {
	Program
	AutoDownload bool `json:"autoDownload"`
	// PageValues is what the page wants to find again at the next start. Copies
	// of the configuration share it: change it with SetPageValue only.
	PageValues map[string]string `json:"pageValues"`
}

// SetPageValue stores value under key. It reports false, and changes nothing,
// when the key or the value is too long, or when it would be one key too many.
func (d *Desktop) SetPageValue(key, value string) bool {
	_, known := d.PageValues[key]
	if len(key) > MaxPageKeyBytes || len(value) > MaxPageValueBytes || !known && len(d.PageValues) >= MaxPageValues {
		return false
	}
	values := make(map[string]string, len(d.PageValues)+1)
	maps.Copy(values, d.PageValues)
	values[key] = value
	d.PageValues = values
	return true
}
