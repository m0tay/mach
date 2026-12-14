#!/usr/bin/env bash
# Build the Arch Linux ARM guest disk image that `machctl vm create arch` boots.
#
# Arch has no official aarch64 disk image, so this assembles one from the
# Arch Linux ARM (ALARM) generic aarch64 rootfs tarball. Run it as root on an
# arm64 Linux host (the CI workflow uses ubuntu-24.04-arm); it needs no KVM.
#
#   sudo scripts/build_arch_image.sh [OUTPUT_DIR]      # writes OUTPUT_DIR/disk.raw
#
# Environment:
#   IMAGE_SIZE   raw disk size (default 5G; Mach grows it to the VM's size and
#                cloud-init growpart extends the root partition and filesystem)
#   BOOTLOADER   grub (default) or systemd-boot
#   ROOTFS_URL   rootfs tarball (default: ALARM's ArchLinuxARM-aarch64-latest)
#   KEYSERVERS   space-separated keyservers used to fetch the ALARM signing key
#
# Trust chain: the tarball is only accepted when its detached PGP signature
# verifies against the ALARM build-system key whose full fingerprint is pinned
# below (the keyserver cannot substitute a different key). Packages installed
# afterwards are verified by pacman against the archlinuxarm keyring shipped in
# that tarball. The tarball URL is plain HTTP and "latest" moves, so the pinned
# fingerprint and signature are the only things trusted; the resulting image is
# pinned by SHA256 in Mach's source after CI publishes it.
#
# Disk layout: GPT, p1 = 512 MiB FAT32 ESP "ESP" mounted at /boot (kernel,
# initramfs, bootloader), p2 = ext4 "root" (PARTLABEL=root, last so growpart can
# extend it). A UEFI fallback loader lives at EFI/BOOT/BOOTAA64.EFI, which is
# what Apple Virtualization.framework's EFI firmware boots.
set -euo pipefail

ROOTFS_URL=${ROOTFS_URL:-http://os.archlinuxarm.org/os/ArchLinuxARM-aarch64-latest.tar.gz}
# Arch Linux ARM Build System <builder@archlinuxarm.org>
ROOTFS_KEY_FPR=68B3537F39A313B3E574D06777193F152BDBE6A6
KEYSERVERS=${KEYSERVERS:-"hkps://keyserver.ubuntu.com hkps://keys.openpgp.org hkps://pgp.mit.edu"}
IMAGE_SIZE=${IMAGE_SIZE:-5G}
BOOTLOADER=${BOOTLOADER:-grub}
ESP_SIZE=512M
CMDLINE="root=PARTLABEL=root rw rootwait console=hvc0 loglevel=4"

# Packages installed on top of the generic rootfs. The kernel is reinstalled so
# it lands on the ESP at /boot.
PACKAGES=(
  linux-aarch64 mkinitcpio
  cloud-init cloud-guest-utils gptfdisk e2fsprogs dosfstools
  openssh sudo util-linux kmod
)

output=${1:-$PWD/out}
work=
loop=
mnt=

log() { printf '==> %s\n' "$*" >&2; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

cleanup() {
  local status=$?
  set +e
  if [[ -n $mnt ]] && mountpoint -q "$mnt"; then
    # gpg-agent started by pacman-key would keep the filesystem busy.
    GNUPGHOME=$mnt/etc/pacman.d/gnupg gpgconf --kill all 2>/dev/null
    umount -R "$mnt"
  fi
  [[ -n $loop ]] && losetup -d "$loop"
  [[ -n $work ]] && rm -rf "$work"
  exit "$status"
}

require_tools() {
  [[ $(id -u) -eq 0 ]] || die "run as root"
  [[ $(uname -m) == aarch64 ]] || die "run on an arm64 host (got $(uname -m))"
  local tool missing=()
  for tool in curl gpg sgdisk losetup mkfs.vfat mkfs.ext4 bsdtar arch-chroot fstrim e2fsck xz udevadm; do
    command -v "$tool" >/dev/null || missing+=("$tool")
  done
  ((${#missing[@]} == 0)) || die "missing tools: ${missing[*]} (apt: curl gnupg gdisk dosfstools e2fsprogs libarchive-tools arch-install-scripts xz-utils)"
  case $BOOTLOADER in grub | systemd-boot) ;; *) die "BOOTLOADER must be grub or systemd-boot" ;; esac
}

# fetch_rootfs downloads the tarball and verifies its signature against the
# pinned fingerprint. It leaves the verified tarball at $work/rootfs.tar.gz.
fetch_rootfs() {
  local gnupg=$work/gnupg server fetched=0
  mkdir -m 0700 "$gnupg"
  log "downloading $ROOTFS_URL"
  curl --fail --silent --show-error --location --retry 5 --retry-all-errors \
    -o "$work/rootfs.tar.gz" "$ROOTFS_URL"
  curl --fail --silent --show-error --location --retry 5 --retry-all-errors \
    -o "$work/rootfs.tar.gz.sig" "$ROOTFS_URL.sig"

  log "fetching signing key $ROOTFS_KEY_FPR"
  for server in $KEYSERVERS; do
    if gpg --homedir "$gnupg" --batch --keyserver "$server" --recv-keys "$ROOTFS_KEY_FPR" 2>/dev/null; then
      fetched=1
      break
    fi
  done
  ((fetched)) || die "could not fetch the Arch Linux ARM signing key from any keyserver"
  gpg --homedir "$gnupg" --batch --with-colons --fingerprint "$ROOTFS_KEY_FPR" |
    awk -F: -v want="$ROOTFS_KEY_FPR" '$1 == "fpr" && $10 == want { found = 1 } END { exit !found }' ||
    die "fetched key does not have fingerprint $ROOTFS_KEY_FPR"

  # VALIDSIG <signing fpr> ... <primary fpr>: accept the pinned key as either.
  gpg --homedir "$gnupg" --batch --status-fd 1 --verify "$work/rootfs.tar.gz.sig" "$work/rootfs.tar.gz" 2>/dev/null |
    awk -v want="$ROOTFS_KEY_FPR" '$1 == "[GNUPG:]" && $2 == "VALIDSIG" && ($3 == want || $NF == want) { ok = 1 } END { exit !ok }' ||
    die "rootfs signature does not verify against $ROOTFS_KEY_FPR"
  ROOTFS_SHA256=$(sha256sum "$work/rootfs.tar.gz" | cut -d' ' -f1)
  log "rootfs signature OK (sha256 $ROOTFS_SHA256)"
}

make_disk() {
  local disk=$work/disk.raw part
  truncate -s "$IMAGE_SIZE" "$disk"
  sgdisk --clear \
    --new=1:2048:+"$ESP_SIZE" --typecode=1:ef00 --change-name=1:ESP \
    --new=2:0:0 --typecode=2:8300 --change-name=2:root "$disk" >/dev/null
  loop=$(losetup --find --show --partscan "$disk")
  udevadm settle
  for part in "${loop}p1" "${loop}p2"; do
    for _ in $(seq 1 50); do
      [[ -b $part ]] && break
      sleep 0.2
    done
    [[ -b $part ]] || die "partition device $part did not appear"
  done
  mkfs.vfat -F 32 -n ESP "${loop}p1" >/dev/null
  mkfs.ext4 -q -F -L root "${loop}p2"
  mnt=$work/mnt
  mkdir "$mnt"
  mount "${loop}p2" "$mnt"
}

extract_rootfs() {
  log "extracting rootfs"
  bsdtar -xpf "$work/rootfs.tar.gz" --numeric-owner -C "$mnt"
  # The generic rootfs ships a U-Boot-oriented /boot; the ESP replaces it.
  rm -rf "${mnt:?}/boot"
  mkdir "$mnt/boot"
  mount "${loop}p1" "$mnt/boot" -o umask=0077
}

# Files written into the new system before any package work, so the kernel
# package's mkinitcpio hook already sees them.
write_config() {
  log "writing system configuration"
  # fstab by partition label; the generic rootfs's U-Boot era entries go away.
  cat >"$mnt/etc/fstab" <<'EOF'
# <device>      <dir>   <type>  <options>                        <dump> <pass>
PARTLABEL=root  /       ext4    rw,relatime                      0      1
PARTLABEL=ESP   /boot   vfat    rw,relatime,fmask=0077,dmask=0077 0     2
EOF

  # Not autodetect: that would trim the initramfs to the CI runner's hardware.
  mkdir -p "$mnt/etc/mkinitcpio.conf.d"
  cat >"$mnt/etc/mkinitcpio.conf.d/mach.conf" <<'EOF'
MODULES=(virtio_blk virtio_pci virtio_net vfat)
HOOKS=(base udev modconf block filesystems fsck)
EOF

  # Networking is rendered by cloud-init from Mach's NoCloud network-config
  # (MAC match, dhcp-identifier: mac) into systemd-networkd units.
  rm -f "$mnt"/etc/systemd/network/*.network
  mkdir -p "$mnt/etc/cloud/cloud.cfg.d"
  cat >"$mnt/etc/cloud/cloud.cfg.d/90-mach.cfg" <<'EOF'
datasource_list: [ NoCloud, None ]
system_info:
  network:
    renderers: [ networkd ]
EOF

  # Mach's agent needs vsock; /Users needs virtiofs; load them early rather
  # than relying on device autoload.
  cat >"$mnt/etc/modules-load.d/mach.conf" <<'EOF'
vsock
vmw_vsock_virtio_transport
virtiofs
virtio_console
EOF

  # Presets, so a first-boot "preset-all" never switches these off.
  mkdir -p "$mnt/etc/systemd/system-preset"
  cat >"$mnt/etc/systemd/system-preset/10-mach.preset" <<'EOF'
enable systemd-networkd.service
enable systemd-resolved.service
enable systemd-timesyncd.service
enable sshd.service
enable cloud-init-local.service
enable cloud-init-main.service
enable cloud-init-network.service
enable cloud-init.service
enable cloud-config.service
enable cloud-final.service
enable mach-pacman-keyring.service
EOF

  # A rootfs-wide keyring would share one local signing key across every VM,
  # so each guest initializes its own on first boot.
  cat >"$mnt/etc/systemd/system/mach-pacman-keyring.service" <<'EOF'
[Unit]
Description=Initialize the pacman keyring
ConditionPathExists=!/etc/pacman.d/gnupg/trustdb.gpg

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/bin/pacman-key --init
ExecStart=/usr/bin/pacman-key --populate archlinuxarm
ExecStartPost=-/usr/bin/gpgconf --homedir /etc/pacman.d/gnupg --kill all

[Install]
WantedBy=multi-user.target
EOF

  printf 'LANG=C.UTF-8\n' >"$mnt/etc/locale.conf"
  ln -sf ../usr/share/zoneinfo/UTC "$mnt/etc/localtime"
  printf 'arch\n' >"$mnt/etc/hostname"
}

# Runs inside the new system through arch-chroot (which also provides /proc,
# /dev, /sys and a working resolv.conf for pacman).
chroot_script() {
  cat <<'EOF'
set -euo pipefail
pacman-key --init
pacman-key --populate archlinuxarm
pacman -Syu --noconfirm
EOF
  printf 'pacman -S --noconfirm %s\n' "${PACKAGES[*]}"
  if [[ $BOOTLOADER == grub ]]; then
    echo 'pacman -S --needed --noconfirm grub'
  fi
  cat <<'EOF'
mkinitcpio -P
test -s /boot/Image
test -s /boot/initramfs-linux.img
ls -d /usr/lib/modules/*/kernel/net/vmw_vsock >/dev/null
test -d /usr/share/pacman/keyrings

# Services.
for unit in systemd-networkd systemd-resolved systemd-timesyncd sshd \
  cloud-init-local cloud-init-main cloud-init-network cloud-init cloud-config cloud-final \
  mach-pacman-keyring; do
  if [ -e "/usr/lib/systemd/system/$unit.service" ] || [ -e "/etc/systemd/system/$unit.service" ]; then
    systemctl enable "$unit.service"
  fi
done
systemctl enable cloud-init.target 2>/dev/null || true
# systemd-firstboot would prompt on the console that Mach does not attach.
systemctl mask systemd-firstboot.service

# Accounts: no default passwords from the generic rootfs. Mach creates the
# host-matching user from the seed.
passwd -l root
if id alarm >/dev/null 2>&1; then userdel -r alarm; fi
EOF
  case $BOOTLOADER in
    grub)
      cat <<EOF
grub-install --target=arm64-efi --efi-directory=/boot --boot-directory=/boot \\
  --removable --no-nvram --no-floppy
cat >/boot/grub/grub.cfg <<'GRUBCFG'
set timeout=0
set default=0
menuentry 'Arch Linux ARM' {
  linux /Image $CMDLINE
  initrd /initramfs-linux.img
}
GRUBCFG
EOF
      ;;
    systemd-boot)
      cat <<EOF
bootctl install --esp-path=/boot --no-variables
mkdir -p /boot/loader/entries
printf 'default arch.conf\ntimeout 0\n' >/boot/loader/loader.conf
cat >/boot/loader/entries/arch.conf <<'ENTRY'
title Arch Linux ARM
linux /Image
initrd /initramfs-linux.img
options $CMDLINE
ENTRY
EOF
      ;;
  esac
  cat <<'EOF'
test -s /boot/EFI/BOOT/BOOTAA64.EFI
# Leave nothing that would keep the filesystem busy.
gpgconf --homedir /etc/pacman.d/gnupg --kill all || true
EOF
}

install_system() {
  log "installing packages and bootloader ($BOOTLOADER)"
  chroot_script >"$work/chroot.sh"
  arch-chroot "$mnt" /bin/bash -e <"$work/chroot.sh"
}

clean_state() {
  log "cleaning machine state"
  GNUPGHOME=$mnt/etc/pacman.d/gnupg gpgconf --kill all 2>/dev/null || true
  # Each VM gets its own identity: empty machine-id means "first boot".
  : >"$mnt/etc/machine-id"
  rm -f "$mnt/var/lib/dbus/machine-id"
  rm -f "$mnt"/etc/ssh/ssh_host_*
  # The keyring is initialized on first boot (mach-pacman-keyring.service).
  rm -rf "$mnt/etc/pacman.d/gnupg"
  rm -rf "${mnt:?}"/var/cache/pacman/pkg/* "${mnt:?}"/var/lib/cloud "${mnt:?}"/var/log/journal \
    "${mnt:?}"/root/.bash_history "${mnt:?}"/root/.gnupg "${mnt:?}"/tmp/* "${mnt:?}"/var/tmp/*
  : >"$mnt/var/log/pacman.log"
  rm -f "$mnt/etc/resolv.conf"
  ln -s ../run/systemd/resolve/stub-resolv.conf "$mnt/etc/resolv.conf"
}

verify_image() {
  log "verifying image contents"
  local path
  for path in boot/Image boot/initramfs-linux.img boot/EFI/BOOT/BOOTAA64.EFI \
    usr/bin/cloud-init usr/bin/growpart usr/bin/sshd usr/bin/sudo usr/bin/useradd; do
    [[ -s $mnt/$path ]] || die "image lacks /$path"
  done
  [[ ! -s $mnt/etc/machine-id ]] || die "machine-id is not empty"
  compgen -G "$mnt/etc/ssh/ssh_host_*" >/dev/null && die "host keys are baked in"
  local root_hash
  root_hash=$(awk -F: '$1 == "root" { print $2 }' "$mnt/etc/shadow")
  [[ $root_hash == '!'* || $root_hash == '*'* ]] || die "root account is not locked"
  ! grep -q '^alarm:' "$mnt/etc/passwd" || die "alarm user still present"
  return 0
}

finish_disk() {
  log "trimming and checking filesystems"
  fstrim "$mnt/boot" || true
  fstrim "$mnt" || true
  sync
  umount -R "$mnt"
  e2fsck -fn "${loop}p2" >/dev/null
  losetup -d "$loop"
  loop=
  mkdir -p "$output"
  mv "$work/disk.raw" "$output/disk.raw"
  chmod 644 "$output/disk.raw"
  {
    echo "rootfs_url=$ROOTFS_URL"
    echo "rootfs_sha256=$ROOTFS_SHA256"
    echo "rootfs_key=$ROOTFS_KEY_FPR"
    echo "bootloader=$BOOTLOADER"
    echo "image_size=$IMAGE_SIZE"
  } >"$output/build-info.txt"
  log "wrote $output/disk.raw"
}

trap cleanup EXIT
require_tools
work=$(mktemp -d "${TMPDIR:-/tmp}/arch-image.XXXXXX")
fetch_rootfs
make_disk
extract_rootfs
write_config
install_system
clean_state
verify_image
finish_disk
