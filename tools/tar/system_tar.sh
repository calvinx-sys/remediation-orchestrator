#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Runs the system GNU tar. Selected by --//tools/tar:use_system_tar.
case "$(tar --version 2>/dev/null)" in
*"GNU tar"*) ;;
*)
	echo "system_tar: --//tools/tar:use_system_tar needs GNU tar, found: $(command -v tar || echo none)" >&2
	exit 1
	;;
esac
exec tar "$@"
