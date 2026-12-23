#!/bin/bash
# kiosk-push.sh - send an update to many kiosks at once.
#
#   server/kiosk-push.sh [--now] simpleclient-update.tar ADDRESS[:PORT]...
#
# The kiosks install it side by side and restart into it, once no one is in a
# session, or right away with --now. One the update does not start on goes back
# to the version it had. The password is asked for, or taken from
# SC_PASSWORD; the user is SC_USER, or root. It has to be the same on all.
set -u
when=idle
[ "${1:-}" = --now ] && { when=now; shift; }
[ $# -ge 2 ] || { sed -n '2,11p' "$0" | cut -c3-; exit 2; }
file=$1; shift
[ -r "$file" ] || { echo "$file cannot be read" >&2; exit 2; }
tar -xOf "$file" version >/dev/null 2>&1 || { echo "$file is not an update" >&2; exit 2; }
user=${SC_USER:-root}
if [ -z "${SC_PASSWORD:-}" ]; then
    read -rsp "Password of $user: " SC_PASSWORD; echo
fi
sum=$(sha256sum "$file" | cut -d' ' -f1)
json() { printf '%s' "$1" | sed 's/[\\"]/\\&/g'; }

push() {
    local at=$1 jar out code
    case $at in *:*) ;; *) at=$at:1166 ;; esac
    # The certificate is the kiosk's own making, which nothing vouches for: -k.
    jar=$(printf '{"user":"%s","password":"%s"}' "$(json "$user")" "$(json "$SC_PASSWORD")" |
        curl -sk -m 30 -D - -o /dev/null -H "Origin: https://$at" -H 'Content-Type: application/json' \
            --data-binary @- "https://$at/login" | tr -d '\r' | sed -n 's/^[Ss]et-[Cc]ookie: \([^;]*\).*/\1/p')
    [ -n "$jar" ] || { echo "$1: no login (away, wrong password, or this address is not let in)"; return 1; }
    out=$(printf 'header = "Cookie: %s"\n' "$jar" | curl -sk -K - -m 3600 -w '\n%{http_code}' \
        -H "Origin: https://$at" -H "X-SHA256: $sum" -H "X-When: $when" -H 'Expect:' \
        -X POST -T "$file" "https://$at/update")
    code=${out##*$'\n'}
    out=$(printf '%s' "${out%$'\n'*}")
    [ "$code" = 200 ] || { echo "$1: ${out:-no answer} ($code)"; return 1; }
    echo "$1: $out installed"
}

pids=()
for a; do push "$a" & pids+=($!); done
rc=0
for p in "${pids[@]}"; do wait "$p" || rc=1; done
exit $rc
