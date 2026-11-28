package emu

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"math/rand"
	"testing"
)

func TestDumpDecodingIsTheBitSwapAndReverses(t *testing.T) {
	// Bits 4 and 5 trade places; nothing else moves.
	for in, want := range map[byte]byte{0x00: 0x00, 0x10: 0x20, 0x20: 0x10, 0x30: 0x30, 0xCF: 0xCF, 0xFF: 0xFF, 0x5A: 0x6A} {
		if got := swapBits45(in); got != want {
			t.Errorf("%#02x -> %#02x, want %#02x", in, got, want)
		}
	}
	image := make([]byte, 0x20000)
	rand.New(rand.NewSource(1)).Read(image)
	back, err := DecodeDump(EncodeDump(image))
	if err != nil || !bytes.Equal(back, image) {
		t.Fatalf("decode(encode(x)) != x: %v", err)
	}
}

func TestDumpShapes(t *testing.T) {
	half := make([]byte, 0x20000)
	rand.New(rand.NewSource(2)).Read(half)
	if _, err := DecodeDump(half); err != nil {
		t.Fatalf("a 128 KiB dump: %v", err)
	}
	mirrored := append(append([]byte(nil), half...), half...)
	if _, err := DecodeDump(mirrored); err != nil {
		t.Fatalf("a mirrored 256 KiB dump: %v", err)
	}
	mirrored[0x20000] ^= 1
	if _, err := DecodeDump(mirrored); err == nil {
		t.Fatal("accepted two different halves")
	}
	if _, err := DecodeDump(make([]byte, 1000)); err == nil {
		t.Fatal("accepted a dump of the wrong size")
	}
}

// Booting the firmware on an erased EEPROM must produce the exact image the
// Python lab used as its factory fixture, in the same number of instructions.
func TestFactoryConfigurationReproducesTheFixture(t *testing.T) {
	rom, _ := load(t)
	cfg, n, err := FactoryConfiguration(rom)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(cfg)
	if hex.EncodeToString(sum[:]) != factorySHA256 || n != 4961543 {
		t.Fatalf("factory image sha256 %x after %d instructions; want %s after 4961543", sum, n, factorySHA256)
	}
}
