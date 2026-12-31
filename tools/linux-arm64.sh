#!/bin/bash
# Runs the tests on Linux arm64, in an emulated machine (no arm64 hardware or KVM needed, but slow).
#   tools/linux-arm64.sh up                    make and start the machine (Ubuntu, with gcc and clang)
#   tools/linux-arm64.sh test gcc|clang [ARG]  cross-build here, run e2e and unit tests there
#   tools/linux-arm64.sh ssh [CMD]             look around
#   tools/linux-arm64.sh down                  stop it; the disk stays for the next "up"
# Needs: go, qemu-system-aarch64, qemu-img, ssh, qemu-efi-aarch64 and ipxe-qemu.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
vm=${ARM64_VM:-${XDG_CACHE_HOME:-$HOME/.cache}/hotcraft/linux-arm64}
port=${ARM64_PORT:-2264}
release=${ARM64_UBUNTU:-26.04}
efi=${ARM64_EFI:-/usr/share/qemu-efi-aarch64/QEMU_EFI.fd}
image=ubuntu-$release-server-cloudimg-arm64.img
kernel=ubuntu-$release-server-cloudimg-arm64-vmlinuz-generic
url=https://cloud-images.ubuntu.com/releases/$release/release

opts=(-i "$vm/key" -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR \
	-o ControlMaster=auto -o ControlPath="$vm/ssh" -o ControlPersist=1h -o ConnectTimeout=20)
there() { ssh "${opts[@]}" -p "$port" root@127.0.0.1 "$@"; }

fetch() { # folder, file
	[ ! -e "$vm/$2" ] || return 0
	curl -fL -o "$vm/$2.part" "$1/$2"
	(cd "$vm" && curl -fsSL "$1/SHA256SUMS" | sed -n "s/ \*$2\$/ *$2.part/p" | sha256sum -c -)
	mv "$vm/$2.part" "$vm/$2"
}

create() {
	fetch "$url" "$image"
	fetch "$url/unpacked" "$kernel"
	mkdir -p "$vm/start"
	[ -e "$vm/key" ] || ssh-keygen -q -t ed25519 -N '' -f "$vm/key"
	cp "$vm/key.pub" "$vm/start/key"
	cat >"$vm/start/init" <<'END'
#!/bin/bash
# Starts instead of systemd, which takes many minutes here.
export HOME=/root PATH=/usr/sbin:/usr/bin:/sbin:/bin DEBIAN_FRONTEND=noninteractive
mount -t proc proc /proc
mount -t sysfs sys /sys
mount -t tmpfs run /run
mount -t tmpfs tmp /tmp
mkdir -p /dev/pts /dev/shm /run/sshd /run/lock
mount -t devpts pts /dev/pts
mount -t tmpfs shm /dev/shm
net=$(ls /sys/class/net | grep -v lo)
ip link set lo up
ip link set "$net" up
ip addr add 10.0.2.15/24 dev "$net"
ip route add default via 10.0.2.2
rm -f /etc/resolv.conf
echo 'nameserver 10.0.2.3' >/etc/resolv.conf
if ! which g++ clang; then
	growpart /dev/vda 1
	resize2fs /dev/vda1
	apt-get -o Acquire::Languages=none update
	apt-get -o Dpkg::Options::=--force-unsafe-io install -y --no-install-recommends gcc g++ clang binutils make
fi
ssh-keygen -A
install -D -m 600 "$(dirname "$0")/key" /root/.ssh/authorized_keys
/usr/sbin/sshd -o UsePAM=no
echo ready
while :; do
	sleep 1000 &
	wait
done
END
	qemu-img create -q -f qcow2 -b "$image" -F qcow2 "$vm/disk.qcow2" 12G
}

up() {
	mkdir -p "$vm"
	[ -e "$vm/disk.qcow2" ] || create
	if ! { [ -e "$vm/pid" ] && kill -0 "$(cat "$vm/pid")" 2>/dev/null; }; then
		tar -cf "$vm/start.tar" -C "$vm" start
		nice -n 5 qemu-system-aarch64 -M virt -cpu max,pauth-impdef=on -smp 2 -m 3G -bios "$efi" \
			-kernel "$vm/$kernel" -append 'root=/dev/vda1 rw console=ttyAMA0 init=/bin/bash -- -c "mkdir -p /start && tar -xf /dev/vdb -C / && exec bash /start/init"' \
			-drive "if=virtio,file=$vm/disk.qcow2" -drive "if=virtio,format=raw,file=$vm/start.tar" \
			-nic "user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:$port-:22" \
			-display none -serial "file:$vm/console" -daemonize -pidfile "$vm/pid"
	fi
	until there true 2>/dev/null; do
		kill -0 "$(cat "$vm/pid")" || exit 1
		sleep 5
	done
	there 'uname -rm; gcc --version | head -1; clang --version | head -1; ldd --version | head -1'
}

run() {
	local cc=$1 cxx=clang++ out
	shift
	[ "$cc" = clang ] || cxx=g++
	out=$(mktemp -d)
	trap 'rm -rf "$out"' RETURN
	export GOOS=linux GOARCH=arm64 CGO_ENABLED=0
	(
		cd "$root"
		go build -o "$out/hcc" ./cmd/hcc
		for p in $(go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.Dir}}{{end}}' ./...); do
			mkdir -p "$out/$(realpath --relative-to="$root" "$p")"
			go test -c -o "$out/$(realpath --relative-to="$root" "$p")/run.test" "$p"
		done
		git ls-files -co --exclude-standard | grep -E '^examples/|/testdata/' | tar -cf - -T - | tar -xf - -C "$out"
	)
	there 'rm -rf hotcraft && mkdir hotcraft'
	tar -czf - -C "$out" . | there 'tar -xzf - -C hotcraft'
	there "cd hotcraft && export CC=$cc CXX=$cxx HOTCRAFT_BIN=\$PWD/hcc HOTCRAFT_WAIT=\${HOTCRAFT_WAIT:-10m} ${ARM64_ENV:-}
		rc=0
		for t in \$(find . -name run.test | sort); do
			(cd \$(dirname \$t) && echo \"== \$(dirname \$t)\" && ./run.test -test.v -test.timeout 5h $(printf '%q ' "$@")) || rc=1
		done
		exit \$rc"
}

case ${1:-} in
up) up ;;
test) shift; run "${@:?gcc or clang}" ;;
ssh) shift; there "$@" ;;
down) there 'sync; echo o >/proc/sysrq-trigger' || true ;;
*) sed -n '2,7s/^# \?//p' "$0" ;;
esac
