package enginetest

import (
	"net/url"
	"testing"
	"time"
)

// unitTimeout limits one unit page, the sum of its tests.
const unitTimeout = 5 * time.Minute

// Result is the outcome of one JavaScript test.
type Result struct {
	// Name is the module and the key in its tests object.
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	// Error holds the message and the stack of a failure.
	Error string `json:"error"`
}

// UnitURL returns the address of the unit page that runs the test modules,
// named by their paths in testdata.
func (s *Server) UnitURL(modules ...string) string {
	return s.URL + AssetPath + "harness/unit.html?" + url.Values{"module": modules}.Encode()
}

// Results waits for the unit page to finish and returns its results.
func (p *Page) Results(t testing.TB) []Result {
	t.Helper()
	return Eval[[]Result](t, p, "unitDone")
}

// Unit runs the test modules of testdata on the unit page in a new browser and
// reports each JavaScript test as a subtest.
func Unit(t *testing.T, modules ...string) {
	t.Helper()
	server := NewServer(t)
	p := NewProfile(t).Start(t).Open(t, server.UnitURL(modules...))
	p.Timeout = unitTimeout
	for _, result := range p.Results(t) {
		t.Run(result.Name, func(t *testing.T) {
			if !result.Passed {
				t.Error(result.Error)
			}
		})
	}
}
