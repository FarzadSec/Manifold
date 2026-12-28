"""The update test's settings check: run with python3 -B -m unittest discover -s deploy/test -p '*_test.py'."""

import json
import os
import subprocess
import sys
import unittest

from settings_after_update import unexpected_changes

# The notice proxy apps showed for an account without proxies, as 0.29.0 and 0.30.0 ship it.
NOTICE_0_29 = "🌐 لینک اشتراک را در مرورگر باز کنید | Open the subscription link in a browser"
NOTICE_0_30 = (
    "⚠️ اشتراک {{UNLIMITED}} شما: {{PROTOCOLS}}\n"
    "❌ این برنامه از آن\u200cها پشتیبانی نمی\u200cکند\n"
    "📴 اول VPN را خاموش کنید\n"
    "🌐 بعد همین لینک را در Chrome باز کنید\n"
    "📖 و بخش «راهنمای اتصال» را بخوانید"
)
CHECK = os.path.join(os.path.dirname(os.path.abspath(__file__)), "settings_after_update.py")


class SettingsAfterUpdate(unittest.TestCase):
    def test_the_old_default_notice_becomes_the_new_one(self):
        before = {"subVpnOnlyTemplate": NOTICE_0_29, "webPort": "2053"}
        after = {"subVpnOnlyTemplate": NOTICE_0_30, "webPort": "2053"}
        self.assertEqual(unexpected_changes(before, after), {})

    def test_an_admins_own_notice_is_kept(self):
        before = {"subVpnOnlyTemplate": "🌐 open the link in Chrome"}
        after = {"subVpnOnlyTemplate": NOTICE_0_30}
        self.assertEqual(
            unexpected_changes(before, after),
            {"subVpnOnlyTemplate": ("🌐 open the link in Chrome", NOTICE_0_30)},
        )

    def test_the_old_notice_turns_into_the_new_default_and_nothing_else(self):
        before = {"subVpnOnlyTemplate": NOTICE_0_29}
        after = {"subVpnOnlyTemplate": ""}
        self.assertEqual(unexpected_changes(before, after), {"subVpnOnlyTemplate": (NOTICE_0_29, "")})

    def test_any_other_change_fails_the_update_beside_the_intended_one(self):
        before = {"subVpnOnlyTemplate": NOTICE_0_29, "webPort": "2053", "subEnable": "true"}
        after = {"subVpnOnlyTemplate": NOTICE_0_30, "webPort": "2054"}
        run = subprocess.run(
            [sys.executable, CHECK, json.dumps(before), json.dumps({"success": True, "obj": after})],
            capture_output=True,
            text=True,
        )
        self.assertEqual(run.returncode, 1)
        self.assertEqual(
            run.stderr.strip(),
            "changed: %r" % {"webPort": ("2053", "2054"), "subEnable": ("true", None)},
        )


if __name__ == "__main__":
    unittest.main()
