# testdata/

Reference results recorded from the Python emulator this one was ported from. They let `go test` check the port without needing Python.

| File | What it holds |
|---|---|
| `boot-reference.jsonl` | one line every 2000 instructions of a boot, PIN entry and `935#`: registers, timer, and a CRC-32 of all RAM and of the EEPROM, then a final summary |
| `instruction-cases.jsonl` | 24,504 single-instruction cases: a random register, flag and memory state (memory is regenerated from a stored seed) and the state the Python CPU left behind |

Neither file contains any of the firmware. The boot trace only compares when the firmware in `rom/` is the image it was recorded against; the test checks that and skips otherwise. The instruction cases need no firmware at all.

The scripts that produced them need the original Python emulator, which isn't published, so they aren't in this repository. `go run ./cmd/romtrace` prints a boot trace in the same format if you want to compare another implementation.
