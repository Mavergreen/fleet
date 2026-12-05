#!/bin/sh
# platform: macOS-only -- uses AppleEvents on an existing operator-owned Chrome or Chromium session.
# spec: browser/README.md -- collect authenticated current-page locators without creating a browser profile or changing grants.
set -eu
umask 077
SELF=$(CDPATH='' cd "$(dirname "$0")" && pwd)
actor_login=;actor_id=
browser='Google Chrome';surface=all;report=$PWD/fleet-browser-inspection-$(date -u +%Y%m%dT%H%M%SZ)-$$.jsonl
while [ $# -gt 0 ];do
 [ $# -ge 2 ] || exit 2
 case "$1" in --browser)browser=$2;;--surface)surface=$2;;--out)report=$2;;--actor-login)actor_login=$2;;--actor-id)actor_id=$2;;*)exit 2;;esac
 shift 2
done
case "$actor_login" in ''|*[!A-Za-z0-9-]*)echo 'An explicit expected GitHub login is required' >&2;exit 2;;esac
case "$actor_id" in ''|0*|*[!0-9]*)echo 'An explicit expected numeric GitHub account ID is required' >&2;exit 2;;esac
[ "$actor_id" -le 9007199254740991 ] || exit 2
package=https://github.com/orgs/Mavergreen/packages/container/mavericks-vm-images/settings
app=https://github.com/organizations/Mavergreen/settings/installations
case "$surface" in
 all)set -- "$package" "$app";;
 package)set -- "$package";;
 app)set -- "$app";;
 *)exit 2;;
esac
case "$browser" in 'Google Chrome'|Chromium);;*)exit 2;;esac
[ "$(uname -s)" = Darwin ] || { echo 'This inspector uses a macOS browser session' >&2;exit 2; }
[ ! -e "$report" ] && [ ! -L "$report" ] || { echo 'Choose a new inspection report path' >&2;exit 2; }
case "$report" in /*);;*)report=$PWD/$report;;esac
w=$(mktemp -d "${TMPDIR:-/tmp}/fleet-ui-inspection.XXXXXX");pending=;trap 'rm -rf "$w";[ -z "$pending" ] || rm -f "$pending"' EXIT
{
 printf '(function(fleetExpectedActor){return (\n'
 cat "$SELF/inspect-page.js"
 printf '\n);})({"login":"%s","id":%s});\n' "$actor_login" "$actor_id"
} > "$w/configured-page.js"
if [ ! -d "/Applications/$browser.app" ] && [ ! -d "$HOME/Applications/$browser.app" ];then
 printf '%s\n' '{"schema":"fleet-browser-inspection/v1","complete":false,"state":"needs-interaction","reason":"browser-not-installed","controls":[]}' > "$w/report"
else
 sed "s/__BROWSER_APP__/$browser/g" "$SELF/inspect-ui.applescript.in" > "$w/inspect.applescript"
 : > "$w/report"
 for url do
  printf 'Inspecting %s\n' "$url" >&2
  if ! /usr/bin/osascript "$w/inspect.applescript" "$url" "$w/configured-page.js" >> "$w/report" 2> "$w/error";then
   printf '%s\n' '{"schema":"fleet-browser-inspection/v1","complete":false,"state":"needs-interaction","reason":"browser-automation-unavailable","controls":[]}' >> "$w/report"
  fi
 done
fi
status=0;count=0
while IFS= read -r line;do
 count=$((count+1))
 case "$line" in
  '{"schema":"fleet-browser-inspection/v1","complete":true,'*) ;;
  '{"schema":"fleet-browser-inspection/v1","complete":false,'*)[ "$status" = 2 ] || status=1;;
  *)status=2;;
 esac
done < "$w/report"
[ "$count" != 0 ] || status=2
pending=$(mktemp "$report.pending.XXXXXX")
cp "$w/report" "$pending"
[ ! -e "$report" ] && [ ! -L "$report" ] || { rm -f "$pending";exit 2; }
mv -n "$pending" "$report"
[ ! -e "$pending" ] || exit 2
pending=
printf 'Inspection report: %s\n' "$report"
exit "$status"
