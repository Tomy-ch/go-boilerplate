#!/usr/bin/env bash
set -euo pipefail
shopt -s nullglob

scratch=${1:?A scratch directory is required}
mkdir -p "$scratch/wheel"
awk '/^graphifyy==/ { entry = 1 } entry && /^[[:space:]]*#/ { exit } entry { print }' \
  python/graphify.txt > "$scratch/graphify-requirement.txt"
[[ -s "$scratch/graphify-requirement.txt" ]] || exit 1
python3 -I -m pip --isolated download --index-url https://pypi.org/simple --no-deps \
  --only-binary=:all: --require-hashes --dest "$scratch/wheel" -r "$scratch/graphify-requirement.txt"
wheels=("$scratch/wheel/"*.whl)
[[ "${#wheels[@]}" -eq 1 ]] || exit 1
python3 -I -m zipfile -e "${wheels[0]}" "$scratch/package"
