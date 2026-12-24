#!/usr/bin/python3
"""CellDock's window: the app's page, full screen, with the phone's own keys.

--background starts it hidden; it shows itself when a call comes in."""
import sys

import gi

gi.require_version("Gdk", "4.0")
gi.require_version("Gtk", "4.0")
gi.require_version("WebKit", "6.0")
from gi.repository import Gdk, Gio, GLib, Gtk, WebKit

HOME = "http://127.0.0.1:7883/"
TOKEN = "/run/celldock-f9900/token"
# Linux key codes, plus the 8 that GTK adds.
KEYS = {169 + 8: "phone", 107 + 8: "end", 158 + 8: "back"}


class App(Gtk.Application):
    def __init__(self):
        super().__init__(application_id="io.celldock.F9900", flags=Gio.ApplicationFlags.HANDLES_COMMAND_LINE)
        self.window = None

    def do_command_line(self, line):
        if self.window is None:
            self.build()
        if "--background" not in line.get_arguments():
            self.show()
        return 0

    def build(self):
        content = WebKit.UserContentManager()
        content.register_script_message_handler("celldock", None)
        content.connect("script-message-received::celldock", self.told)
        self.view = WebKit.WebView(user_content_manager=content, network_session=WebKit.NetworkSession.new_ephemeral())
        dark = Gdk.RGBA()
        dark.parse("#121212")
        self.view.set_background_color(dark)
        self.view.get_settings().set_media_playback_requires_user_gesture(False)
        self.view.connect("decide-policy", self.allow)
        self.view.connect("load-changed", self.loaded)
        self.view.connect("load-failed", lambda *_: (GLib.timeout_add_seconds(2, self.load), True)[1])
        self.view.connect("web-process-terminated", lambda *_: self.load())
        self.view.connect("context-menu", lambda *_: True)
        self.window = Gtk.ApplicationWindow(application=self, title="CellDock", child=self.view, hide_on_close=True)
        self.window.set_default_size(720, 540)
        self.window.fullscreen()
        keys = Gtk.EventControllerKey(propagation_phase=Gtk.PropagationPhase.CAPTURE)
        keys.connect("key-pressed", self.key)
        self.window.add_controller(keys)
        # The page fits the screen; two fingers would only zoom it out of shape.
        pinch = Gtk.GestureZoom(propagation_phase=Gtk.PropagationPhase.CAPTURE)
        pinch.connect("begin", lambda g, _: g.set_state(Gtk.EventSequenceState.CLAIMED))
        self.window.add_controller(pinch)
        self.scheme = Gio.Settings.new("org.gnome.desktop.interface")
        self.scheme.connect("changed::color-scheme", lambda *_: self.theme())
        # The app makes a new token each time it starts.
        self.monitor = Gio.File.new_for_path(TOKEN).monitor_file(Gio.FileMonitorFlags.WATCH_MOVES, None)
        self.monitor.connect("changed", lambda *_: GLib.timeout_add(500, self.load))
        self.load()

    def load(self):
        try:
            with open(TOKEN, encoding="ascii") as f:
                self.view.load_uri(HOME + "?token=" + f.read().strip())
        except OSError:
            GLib.timeout_add_seconds(2, self.load)
        return False

    def loaded(self, _view, event):
        if event == WebKit.LoadEvent.FINISHED:
            self.theme()

    def theme(self):
        light = self.scheme.get_string("color-scheme") == "prefer-light"
        self.tell(f"window.celldockTheme && celldockTheme({'true' if light else 'false'})")

    def allow(self, _view, decision, kind):
        if kind == WebKit.PolicyDecisionType.RESPONSE:
            return False
        uri = decision.get_navigation_action().get_request().get_uri()
        if kind == WebKit.PolicyDecisionType.NAVIGATION_ACTION and uri.startswith(HOME):
            return False
        decision.ignore()
        return True

    def tell(self, script):
        self.view.evaluate_javascript(script, -1, None, None, None, None)

    def key(self, _controller, _value, code, _state):
        name = KEYS.get(code)
        if name is None:
            return False
        self.tell(f"window.celldockKey && celldockKey('{name}')")
        return True

    def told(self, _content, value):
        if value.to_string() == "ring":
            self.show()
        elif value.to_string() == "hide":
            self.window.minimize()

    def show(self):
        self.window.fullscreen()
        self.window.present()
        self.view.grab_focus()


sys.exit(App().run(sys.argv))
