package enginetest_test

import (
	"testing"

	"drop/internal/web/enginetest"
)

func TestCrc32(t *testing.T) {
	enginetest.Unit(t, "crc32_test.js")
}

// Logs how fast the sum is in Chrome. The limit only catches a gross loss,
// because the tests run at the lowest priority.
func TestCrc32Speed(t *testing.T) {
	server := enginetest.NewServer(t)
	b := enginetest.NewProfile(t).Start(t)
	p := b.Open(t, server.URL+enginetest.AssetPath+"harness/blank.html")
	speed := enginetest.Eval[float64](t, p, `import("../js/crc32.js").then(({crc32Update}) => {
		const bytes = new Uint8Array(1 << 20).map((_, i) => i * 31);
		let crc = 0;
		for (let i = 0; i < 64; i++) crc = crc32Update(crc, bytes);
		const start = performance.now();
		for (let i = 0; i < 512; i++) crc = crc32Update(crc, bytes);
		return 512_000 / (performance.now() - start);
	})`)
	t.Logf("CRC-32: %.0f MiB/s", speed)
	if speed < 100 {
		t.Errorf("CRC-32 at %.0f MiB/s, want hundreds", speed)
	}
}
