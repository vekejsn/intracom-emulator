# rom/

This folder is where the emulator looks for the firmware, and it starts empty. The firmware isn't in this repository (`*.bin` is ignored here). You supply a dump of a firmware chip, such as the one in [intracom-payphones](https://github.com/vekejsn/intracom-payphones/tree/master/firmwares/R4R1C), and let `romprep` turn it into the two files the emulator needs:

```
go run ./cmd/romprep -dump path/to/chip-dump.bin
```

| File | What it is | Physical chip |
|---|---|---|
| `firmware.bin` | the 128 KiB image the CPU runs: your dump with two data lines swapped back | AT29C020 in U203 |
| `configuration.bin` | the 32 KiB EEPROM as the firmware initialises it on its first boot | AT28C256E in U204 |

The dump is the chip's contents, either 128 KiB or a 256 KiB file whose two halves are identical (the chip is mirrored). `configuration.bin` isn't a dump of a real phone's settings: `romprep` boots your firmware once on an erased EEPROM in the emulator and saves what the firmware wrote, which takes about a second. Treat it as a lab fixture.

The tests that compare against recorded results are tied to one firmware image (sha256 starting `3a5ee3b0`). With a different image they skip instead of failing, and everything else still runs.
