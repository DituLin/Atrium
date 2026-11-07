#!/bin/sh
# Local synthetic ad-hoc build only. Does not launch, register or install the app.
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
exec python3 "$script_dir/../../adapters/project-companion/build.py" "$@"
