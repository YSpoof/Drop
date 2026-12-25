package desktop

import "testing"

func TestDataDir(t *testing.T) {
	for _, c := range []struct {
		name string
		env  map[string]string
		want string // empty: an error
	}{
		{"home", map[string]string{"HOME": "/home/ana"}, "/home/ana/.local/share/Drop"},
		{"XDG_DATA_HOME", map[string]string{"HOME": "/home/ana", "XDG_DATA_HOME": "/data"}, "/data/Drop"},
		{"relative XDG_DATA_HOME", map[string]string{"HOME": "/home/ana", "XDG_DATA_HOME": "data"},
			"/home/ana/.local/share/Drop"},
		{"nothing", nil, ""},
		{"relative HOME", map[string]string{"HOME": "ana"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := dataDir(func(name string) string { return c.env[name] })
			if got != c.want || (err != nil) != (c.want == "") {
				t.Errorf("dataDir = %q, %v, want %q", got, err, c.want)
			}
		})
	}
}
