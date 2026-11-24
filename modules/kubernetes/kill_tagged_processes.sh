# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Kills the exec commands carrying the given attempt tags.
# Usage: /bin/sh -c <this script> sh <keep_descendants_alive> <grace_seconds> <pid_env_name> <tag>...
#
# How an attempt's processes read in /proc (environ is frozen at exec, so the
# wrapper's own export is visible only to processes started after it):
#   wrapper: tag in cmdline, no tag in environ
#   command: tag in environ, <pid_env_name> equals its own pid
#   child:   tag in environ, <pid_env_name> names a different pid
#
# The scan reads only /proc, so nothing touches a filesystem in the pod. Tags are
# hex from a hash, so unquoted expansion below is safe. A missing sleep only
# shortens the TERM grace, so it is not preflighted.
#
# This script's own command line carries the marker nro-exec-killer, which is
# how concurrent killers skip each other.
keep_descendants_alive=$1
grace_seconds=$2
pid_env_name=$3
shift 3
[ "$#" -eq 0 ] && exit 0

# Only the keep branch splits environ with tr, so a grep-only image keeps the default kill.
required_tools="grep"
[ "$keep_descendants_alive" = "true" ] && required_tools="grep tr"
for tool in $required_tools; do
	command -v "$tool" >/dev/null 2>&1 || {
		echo "cannot kill the exec command: the container image has no $tool" >&2
		exit 3
	}
done
tag_patterns=
for tag in "$@"; do tag_patterns="$tag_patterns -e $tag"; done

# tagged: the pid has a tag in its environment or command line. The /proc/nro-exec-killer
# operand is a file that never exists; it only puts the killer marker in this grep's own
# command line, so another kill running at the same time skips it. -s silences the error.
tagged() {
	grep -q -s -F $tag_patterns "/proc/$1/environ" "/proc/$1/cmdline" /proc/nro-exec-killer 2>/dev/null
}

# collect: every tagged pid, skipping this shell and other killers.
collect() {
	for proc_dir in /proc/[0-9]*; do
		pid=${proc_dir#/proc/}
		[ "$pid" = "$$" ] && continue
		grep -q -s -F nro-exec-killer "$proc_dir/cmdline" 2>/dev/null && continue
		tagged "$pid" && printf '%s ' "$pid"
	done
}

# The scan runs twice: a launch already handed to the container runtime can surface
# moments after the first pass.
tagged_pids=$(collect)
sleep 1
for pid in $(collect); do
	case " $tagged_pids " in *" $pid "*) ;; *) tagged_pids="$tagged_pids $pid" ;; esac
done
[ -z "$tagged_pids" ] && exit 0

# read_stat: state and process group for a pid. The split happens after the last ')'
# because the comm field may contain spaces and parentheses; field 2 (the parent pid)
# is skipped because nothing reads it.
read_stat() {
	stat_state=
	stat_group_id=
	{ read -r stat_line <"/proc/$1/stat"; } 2>/dev/null || return 1
	stat_line=${stat_line##*) }
	set -- $stat_line
	stat_state=$1
	stat_group_id=$3
}

# gone: dead, including an unreaped zombie, which still answers signal probes.
gone() {
	read_stat "$1" || return 0
	case "$stat_state" in Z | X) return 0 ;; esac
	return 1
}

matched() {
	case " $tagged_pids " in *" $1 "*) return 0 ;; esac
	return 1
}

kill_targets=
add_target() { case " $kill_targets " in *" $1 "*) ;; *) kill_targets="$kill_targets $1" ;; esac }
for pid in $tagged_pids; do
	read_stat "$pid" || continue
	if [ "$keep_descendants_alive" = "true" ]; then
		# Keep mode targets the wrapper and the command only (see the header table).
		# Group and parent checks cannot stand in: a detached run is also a tagged
		# group leader, and after the wrapper dies both reparent to pid 1. The pid
		# check compares whole lines (tr splits, grep -x), so 12 never matches 123.
		# An unreadable environment is skipped; the killer-marker operand keeps this
		# grep off another kill's scan.
		[ -r "/proc/$pid/environ" ] || continue
		if ! grep -q -s -F $tag_patterns "/proc/$pid/environ" /proc/nro-exec-killer 2>/dev/null; then
			add_target "$pid"
		elif tr '\0' '\n' <"/proc/$pid/environ" 2>/dev/null | grep -q -x -F "$pid_env_name=$pid"; then
			add_target "$pid"
		fi
		continue
	fi
	group_id=$stat_group_id
	case "$group_id" in '' | *[!0-9]* | 0 | 1)
		add_target "$pid"
		continue
		;;
	esac
	# A group is killed as a group only when its leader is itself a match (our setsid
	# leader). A dead leader proves nothing about the other members, and its pgid can be
	# an unrelated reused pid, so a match in such a group is signalled alone. Our tagged
	# descendants in it are matches themselves; only one that wiped its own environ is
	# missed.
	if matched "$group_id"; then
		add_target "-$group_id"
	else
		add_target "$pid"
	fi
done

# targeted: the pid is named directly or its group is. alive probes only targeted
# matches, since spared descendants stay alive by design.
targeted() {
	case " $kill_targets " in *" $1 "*) return 0 ;; esac
	read_stat "$1" || return 1
	case " $kill_targets " in *" -$stat_group_id "*) return 0 ;; esac
	return 1
}

alive() {
	for pid in $tagged_pids; do
		gone "$pid" && continue
		targeted "$pid" && return 0
	done
	return 1
}

# TERM first so the command can shut down cleanly. The signal comes before the operand
# because dash and busybox reject -- ahead of a negative group operand.
for target in $kill_targets; do kill -TERM "$target" 2>/dev/null; done
waited_seconds=0
while [ "$waited_seconds" -lt "$grace_seconds" ] && alive; do
	sleep 1
	waited_seconds=$((waited_seconds + 1))
done
if alive; then
	for target in $kill_targets; do kill -9 "$target" 2>/dev/null; done
	sleep 1
fi
if alive; then
	survivors=
	for pid in $tagged_pids; do
		gone "$pid" && continue
		targeted "$pid" && survivors="$survivors $pid"
	done
	echo "kill did not land for:$survivors" >&2
	exit 1
fi
exit 0
