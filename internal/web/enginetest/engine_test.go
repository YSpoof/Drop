package enginetest_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"testing"
	"time"

	"drop/internal/web/enginetest"
)

func TestEngine(t *testing.T) {
	enginetest.Unit(t, "engine_test.js")
}

// Two engines under random events. DROP_SEED repeats the steps of a run.
func TestEngineRandom(t *testing.T) {
	server := enginetest.NewServer(t)
	seed := os.Getenv("DROP_SEED")
	if seed == "" {
		seed = fmt.Sprint(rand.Uint32())
	}
	t.Logf("seed %s", seed)
	p := enginetest.NewProfile(t).Start(t).Open(t, server.UnitURL("engineRandom_test.js")+"&seed="+seed)
	p.Timeout = 5 * time.Minute
	for _, result := range p.Results(t) {
		if !result.Passed {
			t.Error(result.Error)
		}
	}
}
