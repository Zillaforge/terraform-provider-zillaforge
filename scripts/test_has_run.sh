#!/usr/bin/env sh
# Copyright (c) HashiCorp, Inc.
# SPDX-License-Identifier: MPL-2.0
#
# Inspects `go test` argv tokens directly via "$@" (no eval re-parse) to detect
# whether a valid -run / --run filter was provided in TESTARGS.
#
# Exit codes:
#   0 - valid -run/--run filter present (caller may bypass full-suite gate)
#   1 - no -run/--run filter present (caller should run full-suite gate)
#   2 - malformed/bare -run/--run flag (missing or empty value)

set -eu

found=0

while [ "$#" -gt 0 ]; do
	arg=$1
	shift

	case "$arg" in
		-args|--args|--)
			# Everything following is passed to the test binary, not `go test`.
			break
			;;
		-run|--run)
			if [ "$#" -eq 0 ]; then
				exit 2
			fi
			val=$1
			case "$val" in
				""|-*)
					exit 2
					;;
			esac
			found=1
			shift
			;;
		-run=*|--run=*)
			val=${arg#*=}
			if [ -z "$val" ]; then
				exit 2
			fi
			found=1
			;;
		-*=*)
			# Any other flag with an inline =value does not consume the next token.
			;;
		# Valued `go test` and `go build` flags that consume the following token.
		-bench|--bench|\
		-benchtime|--benchtime|\
		-blockprofile|--blockprofile|\
		-blockprofilerate|--blockprofilerate|\
		-count|--count|\
		-covermode|--covermode|\
		-coverpkg|--coverpkg|\
		-coverprofile|--coverprofile|\
		-cpu|--cpu|\
		-cpuprofile|--cpuprofile|\
		-exec|--exec|\
		-fuzz|--fuzz|\
		-fuzzminimizetime|--fuzzminimizetime|\
		-fuzztime|--fuzztime|\
		-list|--list|\
		-memprofile|--memprofile|\
		-memprofilerate|--memprofilerate|\
		-mutexprofile|--mutexprofile|\
		-mutexprofilefraction|--mutexprofilefraction|\
		-o|--o|\
		-outputdir|--outputdir|\
		-parallel|--parallel|\
		-shuffle|--shuffle|\
		-skip|--skip|\
		-timeout|--timeout|\
		-trace|--trace|\
		-vet|--vet|\
		-C|--C|\
		-p|--p|\
		-asmflags|--asmflags|\
		-buildmode|--buildmode|\
		-compiler|--compiler|\
		-gccgoflags|--gccgoflags|\
		-gcflags|--gcflags|\
		-installsuffix|--installsuffix|\
		-ldflags|--ldflags|\
		-mod|--mod|\
		-modfile|--modfile|\
		-overlay|--overlay|\
		-pgo|--pgo|\
		-pkgdir|--pkgdir|\
		-tags|--tags|\
		-toolexec|--toolexec|\
		-test.bench|--test.bench|\
		-test.benchtime|--test.benchtime|\
		-test.blockprofile|--test.blockprofile|\
		-test.blockprofilerate|--test.blockprofilerate|\
		-test.count|--test.count|\
		-test.coverprofile|--test.coverprofile|\
		-test.cpu|--test.cpu|\
		-test.cpuprofile|--test.cpuprofile|\
		-test.fuzz|--test.fuzz|\
		-test.fuzzminimizetime|--test.fuzzminimizetime|\
		-test.fuzztime|--test.fuzztime|\
		-test.list|--test.list|\
		-test.memprofile|--test.memprofile|\
		-test.memprofilerate|--test.memprofilerate|\
		-test.mutexprofile|--test.mutexprofile|\
		-test.mutexprofilefraction|--test.mutexprofilefraction|\
		-test.outputdir|--test.outputdir|\
		-test.parallel|--test.parallel|\
		-test.shuffle|--test.shuffle|\
		-test.skip|--test.skip|\
		-test.timeout|--test.timeout|\
		-test.trace|--test.trace)
			if [ "$#" -gt 0 ]; then
				shift
			fi
			;;
		*)
			# Boolean flags (e.g., -v, -cover, -race, -failfast) and positional args
			# do not consume the following token.
			;;
	esac
done

if [ "$found" -eq 1 ]; then
	exit 0
fi
exit 1
