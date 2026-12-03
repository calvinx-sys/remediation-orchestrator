#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Writes the shared libraries and the fonts of the Chromium apt packages to one directory.

set -euo pipefail

packages_tar="$1"
out="$2"

work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
tar -xf "${packages_tar}" -C "${work}"

mkdir -p "${out}/lib" "${out}/etc" "${out}/share"
for file in "${work}"/lib/*-linux-gnu/*.so* "${work}"/usr/lib/*-linux-gnu/*.so* "${work}"/usr/lib/*-linux-gnu/nss/*.so*; do
	case "$(basename "${file}")" in
	# The host supplies glibc and libgcc. A second copy does not match the loader of the host.
	ld-linux-* | libBrokenLocale.* | libanl.* | libc.* | libc_malloc_debug.* | libdl.* | libgcc_s.* | libm.* | libmemusage.* | libnsl.* | libnss_* | libpcprofile.* | libpthread.* | libresolv.* | librt.* | libthread_db.* | libutil.*) continue ;;
	esac
	cp -L "${file}" "${out}/lib/"
done
cp -RL "${work}/etc/fonts" "${out}/etc/fonts"
cp -RL "${work}/usr/share/fonts" "${out}/share/fonts"
