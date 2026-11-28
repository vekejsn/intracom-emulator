# rom/

This folder is where the emulator looks for the firmware, and it starts empty. The firmware belongs to the phone's maker, so it isn't in the repository (`*.bin` is ignored here). You supply a dump of your own phone's firmware chip and let `romprep` turn it into the two files the emulator needs:

```
go run ./cmd/romprep -dump path/to/chip-dump.bin
```

| File | What it is | Physical chip |
|---|---|---|
| `firmware.bin` | the 128 KiB image the CPU runs: your dump with two data lines swapped back | AT29C020 in U203 |
| `configuration.bin` | the 32 KiB EEPROM as the firmware initialises it on its first boot | AT28C256E in U204 |

The dump is the chip's contents, either 128 KiB or a 256 KiB file whose two halves are identical (the chip is mirrored). `configuration.bin` isn't a dump of a real phone's settings: `romprep` boots your firmware once on an erased EEPROM in the emulator and saves what the firmware wrote, which takes about a second. Treat it as a lab fixture.

The tests that compare against recorded results are tied to one firmware image (sha256 starting `3a5ee3b0`). With a different image they skip instead of failing, and everything else still runs.
