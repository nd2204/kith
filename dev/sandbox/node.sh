#!/bin/sh
# Start a sandbox computer: tailscaled through the image's containerboot,
# plus a loop that keeps `kith agent` running once this computer is a kith
# Machine, so restarting the sandbox does not stop sync. While
# /root/agent.off exists (./sandbox.sh offline) the loop leaves it stopped.
machine=/root/.local/share/kith/machine.json

keep_agent() {
	until tailscale status --json 2>/dev/null | grep -q '"BackendState": *"Running"'; do
		sleep 1
	done
	while :; do
		if [ -s "$machine" ] && [ ! -e /root/agent.off ]; then
			kith agent >>/root/agent.log 2>&1
		fi
		sleep 2
	done
}

keep_agent &
exec /usr/local/bin/containerboot
