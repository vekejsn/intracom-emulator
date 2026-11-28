package emu

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
)

// The record the ROM's own append routine stores must be byte-for-byte what the
// Python lab stores: the whole 32 KiB EEPROM, compared by hash.
func TestSeedCallRecordMatchesPython(t *testing.T) {
	rom, cfg := load(t)
	got, err := SeedCallRecord(rom, cfg)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(got)
	want := os.Getenv("SEED_SHA256")
	if want == "" {
		want = seededConfigSHA256
	}
	if hex.EncodeToString(sum[:]) != want {
		t.Fatalf("seeded EEPROM sha256 %x, want %s", sum, want)
	}
	if string(got[0x4000:0x4000+8]) == string(cfg[0x4000:0x4000+8]) {
		t.Fatal("the record slot was not written")
	}
	// Seeding twice is refused: the headers are no longer empty.
	if _, err := SeedCallRecord(rom, got); err == nil {
		t.Fatal("seeded an image that already holds a record")
	}
}

// sha256 of the EEPROM after the Python original's record-append fixture ran on the factory image.
const seededConfigSHA256 = "897be7b5be88ebf543c099a835c674efbb2ccdd5dc04381dfa3aeee6a3fba7ff"
