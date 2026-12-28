#!/usr/bin/env python3
"""What an update did to the panel's settings, which it must leave as they were.

  settings_after_update.py BEFORE AFTER

BEFORE is the "obj" of POST /panel/api/setting/all on the version before, AFTER the whole answer
after the update. It exits non-zero, naming them, when settings changed other than as INTENDED says.
"""

import json
import sys

# The changes an update makes on purpose: key -> (the value before, the one it becomes). Each is an
# old default the new version replaces; an admin's own value is kept and must not show up here.
INTENDED = {
    # 0.30.0 (internal/database/db.go dropLegacySubVpnOnlyTemplate): the notice of proxy apps.
    "subVpnOnlyTemplate": (
        "🌐 لینک اشتراک را در مرورگر باز کنید | Open the subscription link in a browser",
        "⚠️ اشتراک {{UNLIMITED}} شما: {{PROTOCOLS}}\n"
        "❌ این برنامه از آن\u200cها پشتیبانی نمی\u200cکند\n"
        "📴 اول VPN را خاموش کنید\n"
        "🌐 بعد همین لینک را در Chrome باز کنید\n"
        "📖 و بخش «راهنمای اتصال» را بخوانید",
    ),
}


def unexpected_changes(before, after):
    """The settings the update changed other than as INTENDED says: key -> (before, after)."""
    return {
        k: (v, after.get(k))
        for k, v in before.items()
        if after.get(k) != v and INTENDED.get(k) != (v, after.get(k))
    }


def main(argv):
    before, after = json.loads(argv[1]), json.loads(argv[2])["obj"]
    changed = unexpected_changes(before, after)
    if changed:
        sys.exit("changed: %r" % changed)
    for k, v in before.items():
        if after.get(k) != v:
            print("   %s changed as intended: the old default became the new one" % k)


if __name__ == "__main__":
    main(sys.argv)
