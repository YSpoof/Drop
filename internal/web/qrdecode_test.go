package web

import (
	"slices"
	"testing"
)

// blocksM holds the blocks of versions 1 to 6 at error correction level M: how
// many there are, and the data and correction bytes of each (ISO/IEC 18004,
// table 9).
var blocksM = [...]struct{ count, data, correction int }{
	1: {1, 16, 10}, 2: {1, 28, 16}, 3: {1, 44, 26}, 4: {2, 32, 18}, 5: {2, 43, 24}, 6: {4, 27, 16},
}

// qrMasks are the conditions under which a data module is inverted.
var qrMasks = [...]func(x, y int) bool{
	func(x, y int) bool { return (x+y)%2 == 0 },
	func(_, y int) bool { return y%2 == 0 },
	func(x, _ int) bool { return x%3 == 0 },
	func(x, y int) bool { return (x+y)%3 == 0 },
	func(x, y int) bool { return (y/2+x/3)%2 == 0 },
	func(x, y int) bool { return x*y%2+x*y%3 == 0 },
	func(x, y int) bool { return (x*y%2+x*y%3)%2 == 0 },
	func(x, y int) bool { return ((x+y)%2+x*y%3)%2 == 0 },
}

// decodeQR reads a QR code of version 1 to 6 with level M in byte mode, written
// from the standard and not from the library that draws it. It accepts no wrong
// module in the data.
func decodeQR(t *testing.T, modules [][]bool) string {
	t.Helper()
	size := len(modules)
	version := (size - 17) / 4
	if version < 1 || version > 6 || size != 17+4*version {
		t.Fatalf("a QR code of %d modules", size)
	}
	for _, corner := range [][2]int{{0, 0}, {size - 7, 0}, {0, size - 7}} {
		for y := range 7 {
			for x := range 7 {
				ring := max(max(x, 6-x), max(y, 6-y)) - 3 // 0 is the centre, 3 the border
				if modules[corner[1]+y][corner[0]+x] != (ring != 2) {
					t.Fatalf("broken finder pattern at %v", corner)
				}
			}
		}
	}

	bytes := readCodewords(modules, version, qrMasks[readFormat(t, modules)])
	layout := blocksM[version]
	blocks := make([][]byte, layout.count)
	for i, b := range bytes[:layout.count*(layout.data+layout.correction)] {
		blocks[i%layout.count] = append(blocks[i%layout.count], b)
	}
	var data []byte
	for i, block := range blocks {
		if !validBlock(block, layout.correction) {
			t.Fatalf("block %d does not match its correction bytes", i)
		}
		data = append(data, block[:layout.data]...)
	}

	// Four bits name the mode and eight the length, so each byte is shifted.
	if mode := data[0] >> 4; mode != 0b0100 {
		t.Fatalf("mode %04b, want bytes", mode)
	}
	for i := range len(data) - 1 {
		data[i] = data[i]<<4 | data[i+1]>>4
	}
	return string(data[1 : 1+int(data[0])])
}

// readFormat returns the number of the mask from the format information around the
// top left corner, and checks the level and the second copy.
func readFormat(t *testing.T, modules [][]bool) int {
	t.Helper()
	size := len(modules)
	var first, second int
	add := func(bits *int, dark bool) {
		*bits <<= 1
		if dark {
			*bits |= 1
		}
	}
	// From the highest bit to the lowest.
	for _, at := range [][2]int{{0, 8}, {1, 8}, {2, 8}, {3, 8}, {4, 8}, {5, 8}, {7, 8}, {8, 8}, {8, 7}, {8, 5}, {8, 4}, {8, 3}, {8, 2}, {8, 1}, {8, 0}} {
		add(&first, modules[at[1]][at[0]])
	}
	for i := range 7 {
		add(&second, modules[size-1-i][8])
	}
	for i := range 8 {
		add(&second, modules[8][size-8+i])
	}
	if first != second {
		t.Fatalf("format information %015b and %015b", first, second)
	}
	format := first ^ 0b101010000010010
	remainder := format
	for bit := 14; bit >= 10; bit-- {
		if remainder>>bit&1 == 1 {
			remainder ^= 0b10100110111 << (bit - 10)
		}
	}
	if remainder != 0 || format>>13 != 0b00 {
		t.Fatalf("format information %015b, want level M", format)
	}
	return format >> 10 & 7
}

// readCodewords reads the bytes in columns of two, from the right, upwards first.
func readCodewords(modules [][]bool, version int, mask func(x, y int) bool) []byte {
	size := len(modules)
	reserved := func(x, y int) bool {
		finder := x < 9 && (y < 9 || y >= size-8) || x >= size-8 && y < 9
		alignment := version > 1 && x >= size-9 && x < size-4 && y >= size-9 && y < size-4
		return finder || alignment || x == 6 || y == 6
	}
	var bytes []byte
	var current byte
	bits := 0
	upwards := true
	for right := size - 1; right > 0; right -= 2 {
		if right == 6 {
			right-- // the timing pattern
		}
		for i := range size {
			y := i
			if upwards {
				y = size - 1 - i
			}
			for _, x := range [2]int{right, right - 1} {
				if reserved(x, y) {
					continue
				}
				current <<= 1
				if modules[y][x] != mask(x, y) {
					current |= 1
				}
				if bits++; bits%8 == 0 {
					bytes = append(bytes, current)
				}
			}
		}
		upwards = !upwards
	}
	return bytes
}

// validBlock reports whether all syndromes of a Reed-Solomon block are zero.
func validBlock(block []byte, correction int) bool {
	root := byte(1)
	syndromes := make([]byte, correction)
	for i := range syndromes {
		for _, b := range block {
			syndromes[i] = multiply(syndromes[i], root) ^ b
		}
		root = multiply(root, 2)
	}
	return !slices.ContainsFunc(syndromes, func(s byte) bool { return s != 0 })
}

// multiply multiplies in the field of 256 elements with the polynomial 0x11d.
func multiply(a, b byte) byte {
	var product byte
	for ; b > 0; b >>= 1 {
		if b&1 == 1 {
			product ^= a
		}
		overflow := a&0x80 != 0
		a <<= 1
		if overflow {
			a ^= 0x1d
		}
	}
	return product
}
