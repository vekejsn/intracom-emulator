"use strict";

const byID = id => document.getElementById(id);
const keys = "123A456B789C*0#D";
// Faceplate legends differ from the matrix codes used by the ROM and API.
const legends = {
  A: { text: "i" },
  B: { text: "K" },
  C: { label: "Volume", path: "M4 17h16V6L4 17Z" },
  D: { label: "SŽ-style symbol", path: "M2 15h5l4-6m2 6 4-6h5" },
};
const buttons = [];
let state, busy = false, epoch = 0, serviceEdited = false, notice = "";

for (const key of keys) {
  const button = document.createElement("button");
  button.type = "button";
  const legend = legends[key];
  button.textContent = legend?.text ?? (legend ? "" : key);
  if (legend) {
    button.className = "aux-key";
    button.title = `Key sequence code: ${key}`;
  }
  if (legend?.path) {
    const ns = "http://www.w3.org/2000/svg";
    const icon = document.createElementNS(ns, "svg");
    icon.setAttribute("viewBox", "0 0 24 24");
    icon.setAttribute("aria-hidden", "true");
    const path = document.createElementNS(ns, "path");
    path.setAttribute("d", legend.path);
    icon.append(path);
    button.append(icon);
    button.setAttribute("aria-label", legend.label);
  }
  button.onclick = () => send("tap", { keys: key });
  buttons.push(button);
  byID("keypad").append(button);
}

function controlState() {
  const disabled = !state || busy;
  const blocked = disabled || state.stopped || !!state.fault;
  byID("run").disabled = blocked || state.running;
  byID("pause").disabled = disabled || (!state.running && !state.rtc?.sleepClockRuns);
  byID("step").disabled = blocked || state.running;
  byID("type").disabled = byID("step").disabled || !!state.held;
  byID("reset").disabled = disabled;
  byID("service").disabled = disabled;
  byID("handset").disabled = disabled;
  byID("wake").disabled = disabled;
  byID("rtc-advance").disabled = disabled || !!state.rtc?.sleepClockRuns;
  byID("restore").disabled = disabled || state.running;
  byID("insert-card").disabled = blocked || !!state.card;
  byID("remove-card").disabled = disabled || !state.card;
  for (const button of buttons) {
    button.disabled = blocked || !!state.held;
  }
}

function setText(id, value) {
  const element = byID(id);
  if (element.textContent !== value) element.textContent = value;
}

function status(kind, label) {
  byID("status").dataset.state = kind;
  setText("status", label);
}

function feedback(error) {
  const element = byID("feedback");
  const text = error || notice;
  element.dataset.kind = error ? "error" : "notice";
  element.hidden = !text;
  setText("feedback", text);
}

function rtcTime(value) {
  return value.slice(0, 19).replace("T", " ");
}

const hex = (n, width = 4) => "$" + n.toString(16).toUpperCase().padStart(width, "0");
function render(next) {
  state = next;
  const { cpu } = state;
  const label = state.fault ? "Fault" : state.stopped ? "Sleeping" : state.running ? "Running" : "Paused";
  status(label.toLowerCase(), label);
  if (!byID("feedback").dataset.commandError) feedback(state.fault);
  setText("execution-hint", state.fault ? "Reset to restart the firmware."
    : state.stopped ? (state.rtc?.sleepClockRuns ? "The RTC is still running. Wake to boot now." : "Wake to boot now.")
      : state.running ? "Pause to step the CPU or send a key sequence."
        : "Run the firmware or advance it in clock steps.");
  setText("lcd", state.lcdEnabled ? state.lcd.join("\n") : "");
  byID("lcd").classList.toggle("off", !state.lcdEnabled);
  byID("lcd").setAttribute("aria-label", state.lcdEnabled
    ? `Phone display: ${state.lcd.map(line => line.trim()).filter(Boolean).join(" / ") || "blank"}` : "Phone display off");
  setText("hook-state", state.offHook ? "Handset lifted" : "Handset hung up");
  setText("handset", state.offHook ? "Hang up handset" : "Lift handset");
  byID("run").hidden = state.stopped;
  byID("wake").hidden = !state.stopped;
  byID("rtc-advance").hidden = !state.stopped || !state.rtc?.nextAlarm;
  byID("clock").hidden = !state.rtc;
  if (!serviceEdited) byID("service").checked = state.service;
  setText("cpu", [
    `PC ${hex(cpu.PC)}  SP ${hex(cpu.SP)}  CCR ${hex(cpu.CCR, 2)}`,
    `X  ${hex(cpu.X)}  Y  ${hex(cpu.Y)}  A/B ${hex(cpu.A, 2)}/${hex(cpu.B, 2)}`,
    `Bank ${state.bank}   Timer ${hex(state.timer)}${state.stopped ? "   STOP" : state.waiting ? "   WAI" : ""}`,
    `${state.instructions.toLocaleString()} instructions / ${state.steps.toLocaleString()} clock steps`,
    `${state.simulatedMs.toLocaleString()} simulated ms`,
    `Reset profile: ${state.service ? "service" : "customer"}`
  ].join("\n"));
  setText("serial-rx", state.serialArmed ? "Armed" : "Not armed");
  setText("serial-label", `Serial output (${state.uartCount} bytes)`);
  setText("serial-tx", state.uart.match(/../g)?.join(" ") || "None");
  setText("dialed", state.dialed?.join(", ") || "None");
  setText("classified", state.classified?.join(", ") || "None");
  setText("card-state", state.card ? `Card ${state.card.id} inserted. Credit: ${state.card.credit}.` : "No card inserted.");
  byID("alarm-details").hidden = !state.rtc;
  if (state.rtc) {
    byID("rtc-time").dateTime = state.rtc.time;
    setText("rtc-time", rtcTime(state.rtc.time));
    setText("rtc-next", state.rtc.nextAlarm ? rtcTime(state.rtc.nextAlarm) : "Not scheduled");
    setText("alarm-state", `${state.rtc.alarmAsserted ? "Asserted" : "Clear"} · Wakes: ${state.rtc.alarmWakes}`);
  }
  controlState();
}

function send(action, fields = {}) {
  return update("/api/command", "POST", JSON.stringify({ action, ...fields }), action === "reset");
}

async function update(path, method, body, reset = false) {
  if (busy || !state) return;
  epoch++;
  busy = true;
  notice = "";
  delete byID("feedback").dataset.commandError;
  feedback(state.fault);
  controlState();
  try {
    const response = await fetch(path, {
      method, headers: { "Content-Type": "application/json" }, body
    });
    const data = await response.json();
    if (!response.ok) throw new Error(data.error || "Command failed");
    if (reset) serviceEdited = false;
    if (path === "/api/nvm") notice = "Checkpoint restored. The emulator is paused.";
    render(data);
  } catch (error) {
    byID("feedback").dataset.commandError = "true";
    feedback(error.message);
  } finally {
    busy = false;
    controlState();
  }
}

async function poll() {
  if (!busy) {
    const started = epoch;
    try {
      const response = await fetch("/api/state");
      if (!response.ok) throw new Error();
      const data = await response.json();
      if (started === epoch && !busy) render(data);
    } catch {
      if (started === epoch && !busy) {
        state = undefined;
        controlState();
        status("disconnected", "Disconnected");
        setText("execution-hint", "Can't reach the emulator. Start romweb to reconnect.");
      }
    }
  }
  setTimeout(poll, 250);
}

byID("run").onclick = () => send("run");
byID("pause").onclick = () => send("pause");
byID("service").onchange = () => { serviceEdited = true; };
byID("reset").onclick = () => send("reset", { service: byID("service").checked });
byID("handset").onclick = () => send("handset", { offHook: !state.offHook });
byID("wake").onclick = () => send("wake", { resume: true });
byID("rtc-advance").onclick = () => send("sleep_ms", { ms: 86400000 });
byID("restore").onclick = () => byID("checkpoint").click();
byID("card-form").onsubmit = event => {
  event.preventDefault();
  if (!byID("insert-card").disabled) send("insert_card", {
    cardId: byID("card-id").value,
    credit: byID("card-credit").valueAsNumber,
    nominal: byID("card-nominal").valueAsNumber,
  });
};
byID("remove-card").onclick = () => send("remove_card");
byID("checkpoint").onchange = event => {
  const file = event.target.files[0];
  if (file && confirm("Replace working EEPROM and flash and reset the phone?")) {
    update("/api/nvm", "PUT", file);
  }
  event.target.value = "";
};
byID("stepping").onsubmit = event => {
  event.preventDefault();
  if (!byID("step").disabled) send("step", { steps: byID("steps").valueAsNumber });
};
byID("typing").onsubmit = event => {
  event.preventDefault();
  if (!byID("type").disabled) send("type", { keys: byID("keys").value });
};
controlState();
poll();
