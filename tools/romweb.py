"""Standard-library client for a running romweb server."""

import json
from urllib.error import HTTPError
from urllib.request import Request, urlopen


class Phone:
    def __init__(self, base_url="http://127.0.0.1:8765", timeout=10):
        self.base_url = base_url.rstrip("/")
        self.timeout = timeout

    def _request(self, path, method="GET", body=None):
        payload = None if body is None else json.dumps(body).encode("utf-8")
        headers = {} if payload is None else {"Content-Type": "application/json"}
        request = Request(self.base_url + path, payload, headers, method=method)
        try:
            with urlopen(request, timeout=self.timeout) as response:
                return json.load(response)
        except HTTPError as exc:
            with exc:
                detail = exc.read().decode("utf-8", errors="replace").strip()
            try:
                detail = json.loads(detail).get("error", detail)
            except (ValueError, AttributeError):
                pass
            raise RuntimeError(f"romweb HTTP {exc.code}: {detail}") from exc

    def _command(self, action, **fields):
        state = self._request("/api/command", "POST", dict(action=action, **fields))
        if action in {"run", "step", "run_ms", "type"} and state["fault"]:
            raise RuntimeError(f"emulation fault: {state['fault']}")
        return state

    @property
    def state(self):
        return self._request("/api/state")

    @property
    def display(self):
        state = self.state
        return tuple(state["lcd"]) if state["lcdEnabled"] else ("", "")

    def pause(self):
        return self._command("pause")

    def run(self):
        """Start background execution, as with the dashboard's Run button."""
        return self._command("run")

    def reset(self, *, service=None, off_hook=None):
        return self._command("reset", service=service, offHook=off_hook)

    def step(self, steps):
        return self._command("step", steps=steps)

    def run_ms(self, ms):
        """Advance simulated time while paused (1 to 10,000 ms per call)."""
        return self._command("run_ms", ms=ms)

    def handset(self, off_hook):
        return self._command("handset", offHook=off_hook)

    def insert_card(self, card_id="0034560100000078", *, credit=100, nominal=100):
        return self._command("insert_card", cardId=card_id, credit=credit, nominal=nominal)

    def remove_card(self):
        return self._command("remove_card")

    def wake(self, *, resume=None):
        """Cold-boot from STOP, keeping NVM. Pass resume=False for a paused boot."""
        return self._command("wake", resume=resume)

    def sleep_ms(self, ms):
        """With RTC wake enabled, advance the paused RTC up to the first alarm."""
        return self._command("sleep_ms", ms=ms)

    def key(self, key, pressed):
        return self._command("key", keys=key, pressed=pressed)

    def type_keys(self, keys):
        return self._command("type", keys=keys)

    def wait_for_display(self, text, *, budget_ms=10_000, slice_ms=20):
        """Look for text on the LCD between bounded runs; no wall-clock sleep."""
        if budget_ms < 0 or not 1 <= slice_ms <= 10_000:
            raise ValueError("invalid display wait budget or slice")
        state = self.state
        while True:
            if state["fault"]:
                raise RuntimeError(f"emulation fault: {state['fault']}")
            if state["lcdEnabled"] and text in "\n".join(state["lcd"]):
                return state
            if state["stopped"]:
                raise RuntimeError("phone is asleep (CPU STOP); call wake() or lift the handset")
            if not budget_ms:
                raise TimeoutError(f"LCD did not show {text!r}: {state['lcd']!r}")
            amount = min(budget_ms, slice_ms)
            state = self.run_ms(amount)
            budget_ms -= amount

    def checkpoint(self):
        return self._request("/api/nvm")

    def restore(self, checkpoint):
        return self._request("/api/nvm", "PUT", checkpoint)
