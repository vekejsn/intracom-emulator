# intracom-emulator

A Go emulator for the firmware of an Intracom card payphone: the 68HC11 CPU, the board around it (memory banks, EEPROM, flash, keypad matrix, clock, serial port), and enough of a driver to boot the phone, enter the service PIN and make a maintenance call-home to a server over TCP. It was built to test int_manager, a server for these phones, without a real phone.

Every board detail is a provisional model: the CPU is functional, not cycle accurate, and nothing has been compared with a real phone.

**The firmware isn't included in this repository.** You need a dump of a firmware chip (one is in [intracom-payphones](https://github.com/vekejsn/intracom-payphones/tree/master/firmwares/R4R1C)), and `romprep` builds what the emulator needs from it. See [rom/README.md](rom/README.md).

## Getting started

```
go build ./...
go run ./cmd/romprep -dump chip-dump.bin      # writes rom/firmware.bin and rom/configuration.bin
go test ./...
```

Without a dump the tests that need the firmware skip, and the rest run.

## Emulator Web UI

![Intracom INT payphone emulator with the handset hung up, the ROM asleep, and the next RTC alarm visible](docs/romweb.png)

```sh
go run ./cmd/romweb
```

Open [http://127.0.0.1:8765](http://127.0.0.1:8765). It uses the same ROM and EEPROM files as `romphone` and starts paused. Click **Run** or advance a fixed number of clock steps with **Step**. The LCD, registers, keypad contacts, and recent serial output all come from the running emulator.

For service/PIN entry, check **Hold service/PIN contact on next reset**, click **Reset**, then **Run**. Your EEPROM image determines which settings and PIN are in effect. Reset keeps working EEPROM and flash in memory; exiting discards changes. Use `-rom` and `-config` to select other input images, `-flash` to attach the two-image flash, or `-port 0` to pick a free loopback port.

If the dashboard shows **Sleeping**, click **Wake** to boot immediately, even with the handset already lifted or no alarm scheduled. Lifting the handset from on-hook also wakes it. Keypad buttons don't wake it. Both wake controls boot the ROM from reset with its working EEPROM and flash intact; they don't resume at the instruction after `STOP`.

RTC wake-up is on by default; use `-rtc-wake=false` to turn it off. If the running firmware programs an alarm and enters `STOP`, the RTC keeps ticking while the CPU sleeps. At the alarm the emulator boots with EEPROM, flash, and RTC state intact and supplies alarm status on scanner input 8. This is not a verified circuit. To trigger a scheduled alarm without waiting, click **Pause** if the clock is running, then **Advance to alarm** and **Run**. Unlike **Wake**, this presents the RTC alarm to the firmware.

Use `romphone` for maintenance calls over raw TCP or SIP/V.23.

### Try a test card

Run the phone with the handset lifted until the LCD asks for a card. Open **Test card**, then click **Insert card**. The ROM decides whether to accept the synthetic card. You may need an EEPROM and flash configured for that card range and dial plan. The reader supports reading and updating the test balance; it doesn't emulate a physical card or connect a paid call to a line. **Remove card** ejects it, and rebooting clears it. Scripts can use `phone.insert_card()` and `phone.remove_card()`.

### Script the phone

The browser and scripts control the same phone. See [the HTTP API](cmd/romweb/web/openapi.json), served at `/openapi.json`. With `romweb` running, start Python from the repository root:

```python
from tools.romweb import Phone

phone = Phone()
phone.reset(service=False, off_hook=True)
phone.wait_for_display("INTRODUCETI CARTELA", budget_ms=10_000)
phone.type_keys("911")
state = phone.run_ms(500)
print(state["lcd"], state["classified"])
```

Use `run_ms()` or `step()` while paused instead of sleeping. `handset()` changes the hook contact; `key()` holds or releases a single keypad contact, while `type_keys()` advances time between presses. LCD text and dialing results depend on the ROM and EEPROM you loaded.

Lifting the handset from on-hook while asleep wakes the phone and resumes background execution if it was running before sleep. For a deterministic wake at the reset vector, use `phone.wake(resume=False)`.

With RTC wake enabled, `phone.sleep_ms(ms)` advances just the clock during a paused `STOP`. It stops at the first eligible alarm, leaving the new boot paused at the reset vector. Inspect `phone.state["rtc"]` for the next alarm or the number of RTC wakes.

The dashboard and Python client can export and restore EEPROM/flash checkpoints (`GET`/`PUT /api/nvm`). Keep them local: EEPROM may contain terminal settings and keys. Restore requires the same ROM and a paused phone. It resets the CPU, so it isn't a full execution snapshot.

## romphone

`romphone` is an emulated phone that calls a server. It boots the firmware, types the PIN and `935#`, then carries the phone's serial bytes to and from a TCP socket.

```
go build -o romphone ./cmd/romphone
./romphone -connect 127.0.0.1:7777 -seed-call -flash -expect-plan 3fd3f9728341
```

| Flag | |
|---|---|
| `-connect` | the server's raw TCP line |
| `-seed-call` | put one synthetic call record in the phone's memory, using the ROM's own append routine |
| `-flash` | attach the two-image flash, which dial-plan downloads need |
| `-save-state DIR`, `-state DIR` | keep the phone's EEPROM and flash after a call, and call again later as that same phone |
| `-expect004 N`, `-expect-plan SHA` | after the call, check parameter 004 or the plan region in both flash images, and fail if they differ |
| `-terminal`, `-key297`, `-key298` | the phone's identity and DES inputs |
| `-turnaround` | the line delay before a reply starts to arrive (default 250 ms of emulated time) |
| `-v` | print every frame |

It prints a JSON report and exits 1 if the call didn't end in the ROM's own `OK` cleanup or a check failed.

The phone and the server take turns. After each frame the phone sends, emulated time stands still until the server's reply is in, so the firmware's own timeouts can't fire because a real network was slower than an emulated clock. The firmware does need the reply to arrive a short while after its frame (it ignores an instant one, and the first version of this bridge stalled for exactly that reason); `-turnaround` supplies that delay.

### Outbound V.23 over SIP

```sh
go run ./cmd/romphone -sip lab@127.0.0.1:5060 -v
```

For `int_manager`, set `INT_LINES=sip`, `INT_SIP_LISTEN=127.0.0.1:5060`, and `INT_SIP_RTP_LISTEN=127.0.0.1:10000`. Configure a terminal whose ID and keys match `romphone`. The server's default V.23 role and opening token match this caller. The SIP target controls routing; the ROM's dialed digits are reported separately.

The phone sends V.23 FSK as G.711 audio over RTP. The default is PCMU, with phone TX at 75 baud and RX at 1200. Use `-sip-codec pcma` for A-law or `-v23-tx 1200` to swap channels; match the peer settings. This is direct IPv4 SIP/UDP, without registration, proxy routing, NAT traversal, or encrypted media. Physical interoperability remains untested. Raw TCP still works as before.

### Provision and check the dial plan

For a loopback test, start `int_manager` with its TCP listener on `127.0.0.1:7777`. Set parameter `4 = 65` for the lab terminal and attach a rates file with `0800 free`, `07 paid 1`, `911 free`, and `97 barred` in its `plan:` section. Attach flash so the ROM can install the download, then boot the saved phone and key the test numbers:

```powershell
go run ./cmd/romphone -connect 127.0.0.1:7777 -flash -expect004 65 -expect-plan c35bf99d5d81 -save-state saved
go run ./cmd/romdial -state saved -numbers '0800123456,0712345,911,97' -expect '0800123456=free,0712345=paid1,911=free,97=barred'
```

The hash above is for that exact four-prefix plan. If you change it, use the hash from `int_manager rates <name>`. In the loopback trial, `int_manager` confirmed the write to parameter 004 and both flash copies matched the compiled plan. The ROM changed `0800123456` from paid to free. `romdial -v` shows each decision as the digits go in: the downloaded plan barred `97`, but later digits produced `undecided` when the test kept typing. This checks the ROM's classifier; it doesn't place a customer call on a real line.

To check the setting write over a direct SIP call instead, use the SIP listener described above and a lab phone configuration with `4 = 65` and no rates file attached. This trial verified `int_manager`'s write and read-back over V.23 audio, without downloading the plan:

```powershell
go run ./cmd/romphone -sip lab@127.0.0.1:5060 -expect004 65
```

### Automatic call-in

```powershell
go run ./cmd/romphone -auto -config scheduled-eeprom.bin -sip lab@127.0.0.1:5060 -v
```

`-auto` boots on-hook and lets the ROM decide when to call. It skips the service PIN and `935#`, advances only the virtual RTC while the CPU sleeps, and opens the connection once the ROM dials and enables its serial receiver. It attempts one maintenance call, not a background service. Omit `-sip` and use `-connect` for the raw TCP trial.

Use a provisioned EEPROM with a maintenance schedule, route, terminal ID, and keys (`-config` or `-state`). Automatic mode uses those values as supplied. The clock starts at `2026-11-14T10:00:00Z` unless you set `-rtc-start`. The command tries up to four alarm wakes by default; use `-alarm-wakes` if the scheduled call is further away. The report shows the number of alarm wakes and the RTC time when the ROM was ready to connect. Automatic calls are checked against the firmware's termination frame and cleanup, not the service menu's `OK` display.

## romdial

`romdial` asks the firmware how it classifies a number. It boots a phone the way a customer finds it (normal reset, handset input held low), keys the number a digit at a time and reads the answer the ROM's classifier returns: free, barred, paid category 0 to 9, or not yet decided.

```
./romdial -numbers 0800123456,911,5551234                       # the phone as built: the ROM's own table
./romdial -state saved/ -numbers 0800123456,911,5551234 -v      # a phone a call left behind, with its downloaded plan
```

`-state` takes the directory `romphone -save-state` wrote. `-expect "0800123456=free,911=free"` exits 1 if an answer differs. Each number gets its own boot (about 0.2 s).

On the factory phone, `0800...` settles at `08` as paid category 1, which is why a free `0800` needs a downloaded plan; `911` is free and `971...` is barred. After a download `0800...` is free, and a number the plan doesn't list is classified as paid category 0.


## Layout

```
emu/optable.go      opcode tables, generated from MAME's disassembler source (tools/gen_optable.py, NOTICE)
emu/cpu.go          the CPU
emu/board.go        memory map, serial port, SPI, timer, display
emu/devices.go      EEPROM, flash, keypad, two-wire bus, clock
emu/rom.go          raw dump decoding, the first-boot configuration
emu/phone.go        boots a phone, types the PIN, runs a call; the serial bridge
emu/seed.go         stores a synthetic call record the way the ROM does
emu/customer.go     a phone as a customer finds it, and the classifier hook
cmd/romprep         builds rom/ from your firmware dump
cmd/romphone        the phone that calls a server
cmd/romdial         keys numbers on a customer phone and prints the firmware's classification
cmd/romtrace        prints the boot trace, for comparing implementations
cmd/romweb          serves the local interactive ROM dashboard
```

## Regenerating the opcode table

```
curl -O https://raw.githubusercontent.com/mamedev/mame/master/src/devices/cpu/mc68hc11/hc11dasm.cpp
python tools/gen_optable.py hc11dasm.cpp emu/optable.go
```

## Not done

The emulator doesn't connect customer calls or model physical line answer supervision. The card reader is a lab fixture, and the SIP transport is for maintenance calls.

## License

GPL-3.0, see [LICENSE](LICENSE). `emu/optable.go` is generated from MAME's BSD-3-Clause disassembler tables; the notice is in [NOTICE](NOTICE). The firmware you load is not covered by either.
