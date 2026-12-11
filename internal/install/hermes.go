package install

const hermesManifest = `name: klaigo
version: "1"
description: klaigo night loop (session times, wind-down line, morning view)
provides_hooks: [on_session_start, pre_llm_call, on_session_end]
`

// hermesPlugin forwards Hermes hook calls to `klaigo hook --harness hermes`.
// Hermes runs every session in one gateway process whose working directory
// is not the session's, so the plugin passes ctx.session_cwd() explicitly.
const hermesPlugin = `"""klaigo hooks for Hermes Agent. Written by klaigo install; removed by klaigo uninstall."""
import json
import logging
import subprocess

log = logging.getLogger(__name__)
KLAIGO = @@KLAIGO@@
TIMEOUT = 2


def register(ctx):
    def call(name, *args):
        f = getattr(ctx, name, None)
        try:
            return f(*args) if f else None
        except Exception:
            return None

    def human_turn(parent_session_id=""):
        return not (parent_session_id or call("in_delegated_child") or call("fork_origin") or call("turn_origin"))

    def run(event, session_id):
        cwd = call("session_cwd") or ""
        payload = {"session_id": session_id or "", "cwd": cwd, "source": call("session_source") or ""}
        try:
            p = subprocess.run([KLAIGO, "hook", "--harness", "hermes", event], input=json.dumps(payload),
                               capture_output=True, text=True, timeout=TIMEOUT)
        except Exception as e:  # includes a timeout: never block the turn
            log.debug("klaigo hook skipped: %s", e)
            return None
        out = (p.stdout or "").strip()
        if p.returncode != 0 or not out:
            return None
        try:
            d = json.loads(out)
        except ValueError:
            return None
        if d.get("notice"):
            call("post_message", d["notice"])
        return d.get("context") or None

    def on_session_start(session_id="", **_):
        run("session-start", session_id)

    def pre_llm_call(session_id="", parent_session_id="", **_):
        if not human_turn(parent_session_id):
            return None
        text = run("prompt", session_id)
        return {"context": text} if text else None

    def on_session_end(session_id="", **_):
        run("stop", session_id)

    ctx.register_hook("on_session_start", on_session_start)
    ctx.register_hook("pre_llm_call", pre_llm_call)
    ctx.register_hook("on_session_end", on_session_end)
`
