#!/bin/sh
# test/browsernetns.sh CMD... — run one browser-scope command inside a fresh,
# isolated Linux network namespace with loopback, one stable non-loopback
# interface (dummy0: 198.18.0.1/24, fd00:a110::1/64 nodad), two dummy0 host
# routes for Firefox WebRTC ICE default-address discovery (8.8.8.8/32 and
# 2001:4860:4860::8888/128), and no default route.
#
# Host interface churn (WireGuard endpoints, DHCP renewals, container veths,
# IPv6 router advertisements) emits netlink RTM_NEWADDR/RTM_DELADDR events in
# the host network namespace, making Chromium abort in-flight local fetches with
# net::ERR_NETWORK_CHANGED. Giving each browser shard its own network namespace
# isolates both the test server and the browser from host netlink churn while
# keeping the host PID namespace intact so run_race_scope.sh's stray-process
# reaper sees every descendant.
set -u

die() {
	echo "browsernetns: $*" >&2
	exit 1
}

[ "$#" -gt 0 ] || die "usage: browsernetns.sh CMD [ARGS...]"

if [ "$(uname -s)" != "Linux" ]; then
	die "Linux network namespaces are not supported on $(uname -s)"
fi

# Validate the pre-warmed genesis copy under its own name before entering the
# offline namespace (max age 45m = 2700s of the 1h cache TTL).
cache_path=${AII_GENESIS_CACHE:-}
cold_msg="cold, missing, or expired genesis copy at ${cache_path:-<unset>}; warm it in the host namespace before entering"
if [ -z "$cache_path" ] || [ -L "$cache_path" ] || [ ! -f "$cache_path" ] || [ ! -s "$cache_path" ]; then
	die "$cold_msg"
fi
owner_uid=$(stat -c '%u' "$cache_path" 2>/dev/null) || die "$cold_msg"
[ "$owner_uid" = "$(id -u)" ] || die "$cold_msg (owned by uid $owner_uid, expected $(id -u))"
perm=$(stat -c '%a' "$cache_path" 2>/dev/null) || die "$cold_msg"
case "$perm" in
	?00) ;;
	*) die "$cold_msg (mode $perm permits group or other access)" ;;
esac
mtime=$(stat -c '%Y' "$cache_path" 2>/dev/null) || die "$cold_msg"
now=$(date +%s)
age=$((now - mtime))
if [ "$age" -gt 2700 ] || [ "$age" -lt -60 ]; then
	die "$cold_msg (age ${age}s exceeds 2700s)"
fi

for tool in unshare ip readlink; do
	command -v "$tool" >/dev/null 2>&1 || die "required tool '$tool' not found on PATH"
done

outer_netns=$(readlink /proc/self/ns/net 2>/dev/null) || die "cannot read /proc/self/ns/net"
[ -n "$outer_netns" ] || die "empty /proc/self/ns/net"

if unshare --net true >/dev/null 2>&1; then
	set -- unshare --net /bin/sh -c '
		set -u
		outer=$1
		shift
		inner=$(readlink /proc/self/ns/net 2>/dev/null || true)
		if [ -z "$inner" ] || [ "$inner" = "$outer" ]; then
			echo "browsernetns: network namespace did not change from $outer" >&2
			exit 1
		fi
		ip link set lo up || { echo "browsernetns: cannot bring up lo" >&2; exit 1; }
		ip link add dummy0 type dummy || { echo "browsernetns: cannot create dummy0" >&2; exit 1; }
		ip addr add 198.18.0.1/24 dev dummy0 || { echo "browsernetns: cannot assign IPv4 on dummy0" >&2; exit 1; }
		ip addr add fd00:a110::1/64 dev dummy0 nodad || { echo "browsernetns: cannot assign IPv6 on dummy0" >&2; exit 1; }
		ip link set dummy0 up || { echo "browsernetns: cannot bring up dummy0" >&2; exit 1; }
		ip route add 8.8.8.8/32 dev dummy0 scope link src 198.18.0.1 || { echo "browsernetns: cannot add 8.8.8.8/32 host route on dummy0" >&2; exit 1; }
		ip -6 route add 2001:4860:4860::8888/128 dev dummy0 src fd00:a110::1 || { echo "browsernetns: cannot add 2001:4860:4860::8888/128 host route on dummy0" >&2; exit 1; }
		ip -4 addr show dev lo | grep -q "127\.0\.0\.1/" || { echo "browsernetns: lo missing 127.0.0.1" >&2; exit 1; }
		ip -4 addr show dev dummy0 | grep -q "198\.18\.0\.1/" || { echo "browsernetns: dummy0 missing 198.18.0.1" >&2; exit 1; }
		def4=$(ip route show default) || { echo "browsernetns: cannot query IPv4 default route" >&2; exit 1; }
		def6=$(ip -6 route show default) || { echo "browsernetns: cannot query IPv6 default route" >&2; exit 1; }
		if [ -n "$def4" ] || [ -n "$def6" ]; then
			echo "browsernetns: default route unexpectedly present inside isolated namespace" >&2
			exit 1
		fi
		AII_BROWSER_NETNS_ACTIVE=1 exec "$@"
	' sh "$outer_netns" "$@"
	exec "$@"
fi

if unshare --user --map-root-user --net true >/dev/null 2>&1; then
	set -- unshare --user --map-root-user --net /bin/sh -c '
		set -u
		outer=$1
		shift
		inner=$(readlink /proc/self/ns/net 2>/dev/null || true)
		if [ -z "$inner" ] || [ "$inner" = "$outer" ]; then
			echo "browsernetns: network namespace did not change from $outer" >&2
			exit 1
		fi
		ip link set lo up || { echo "browsernetns: cannot bring up lo" >&2; exit 1; }
		ip link add dummy0 type dummy || { echo "browsernetns: cannot create dummy0" >&2; exit 1; }
		ip addr add 198.18.0.1/24 dev dummy0 || { echo "browsernetns: cannot assign IPv4 on dummy0" >&2; exit 1; }
		ip addr add fd00:a110::1/64 dev dummy0 nodad || { echo "browsernetns: cannot assign IPv6 on dummy0" >&2; exit 1; }
		ip link set dummy0 up || { echo "browsernetns: cannot bring up dummy0" >&2; exit 1; }
		ip route add 8.8.8.8/32 dev dummy0 scope link src 198.18.0.1 || { echo "browsernetns: cannot add 8.8.8.8/32 host route on dummy0" >&2; exit 1; }
		ip -6 route add 2001:4860:4860::8888/128 dev dummy0 src fd00:a110::1 || { echo "browsernetns: cannot add 2001:4860:4860::8888/128 host route on dummy0" >&2; exit 1; }
		ip -4 addr show dev lo | grep -q "127\.0\.0\.1/" || { echo "browsernetns: lo missing 127.0.0.1" >&2; exit 1; }
		ip -4 addr show dev dummy0 | grep -q "198\.18\.0\.1/" || { echo "browsernetns: dummy0 missing 198.18.0.1" >&2; exit 1; }
		def4=$(ip route show default) || { echo "browsernetns: cannot query IPv4 default route" >&2; exit 1; }
		def6=$(ip -6 route show default) || { echo "browsernetns: cannot query IPv6 default route" >&2; exit 1; }
		if [ -n "$def4" ] || [ -n "$def6" ]; then
			echo "browsernetns: default route unexpectedly present inside isolated namespace" >&2
			exit 1
		fi
		AII_BROWSER_NETNS_ACTIVE=1 exec "$@"
	' sh "$outer_netns" "$@"
	exec "$@"
fi

die "cannot create isolated network namespace (neither 'unshare --net' nor 'unshare --user --map-root-user --net' is permitted on this host)"
