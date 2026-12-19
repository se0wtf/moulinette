#!/usr/bin/env bash
#
# survey-cameras.sh — Scan a directory tree for video files and report
# camera models and their color modes, using exiftool.
#
# Usage: ./survey-cameras.sh /path/to/source/library
#
# Requires: exiftool 13.05+ (for DJI djmd protobuf support)
#
set -uo pipefail

SOURCE_DIR="${1:?Usage: $0 /path/to/source/library}"

if [ ! -d "$SOURCE_DIR" ]; then
  echo "Error: '$SOURCE_DIR' is not a directory" >&2
  exit 1
fi

if ! command -v exiftool &>/dev/null; then
  echo "Error: exiftool not found. Install it first." >&2
  exit 1
fi

echo "Scanning: $SOURCE_DIR"
echo ""

RAW_FILE=$(mktemp)
trap 'rm -f "$RAW_FILE"' EXIT

# Find all video files, handling spaces and special characters in paths
find "$SOURCE_DIR" -type f \
  \( -iname "*.mp4" -o -iname "*.mov" -o -iname "*.mkv" \
     -o -iname "*.avi" -o -iname "*.mts" -o -iname "*.m2ts" \
     -o -iname "*.ts" -o -iname "*.lrv" \) \
  -print0 | while IFS= read -r -d '' file; do

  # Extract camera make and model (don't let failures abort the script)
  make=$(exiftool -s3 -Make "$file" 2>/dev/null | head -1 || true)
  model=$(exiftool -s3 -Model "$file" 2>/dev/null | head -1 || true)

  # Try multiple color mode fields (varies by manufacturer)
  color=""
  for field in ColorMode ColorModeSetting PictureControlData ColorSpace Gamma; do
    val=$(exiftool -s3 -"$field" "$file" 2>/dev/null | head -1 || true)
    if [ -n "$val" ]; then
      color="$val"
      break
    fi
  done
  [ -z "$color" ] && color="unknown"

  # Also try QuickTime-specific color keys (DJI, Apple)
  qt_color=""
  for field in ColorGammaSxS ColorPrimaries TransferCharacteristics; do
    val=$(exiftool -s3 -"$field" "$file" 2>/dev/null | head -1 || true)
    if [ -n "$val" ]; then
      qt_color="$val"
      break
    fi
  done

  # Build camera identifier
  camera="${make} ${model}"
  camera=$(echo "$camera" | xargs 2>/dev/null || echo "$camera")
  [ -z "$camera" ] && camera="Unknown"

  # Combine color info
  color_info="$color"
  if [ -n "$qt_color" ]; then
    color_info="${color_info} | ${qt_color}"
  fi

  echo -e "${camera}\t${color_info}" >> "$RAW_FILE"
done

# Check if we found anything
if [ ! -s "$RAW_FILE" ]; then
  echo "No video files found in: $SOURCE_DIR"
  echo ""
  echo "Debug: listing all files (first 20):"
  find "$SOURCE_DIR" -type f 2>/dev/null | head -20
  exit 0
fi

echo "=== Camera Model / Color Mode Survey ==="
echo ""

# Group by camera (field 1), then list unique color modes (field 2).
# Sort first so consecutive lines share camera/color, then collapse runs
# with awk. Tab-delimited fields preserve spaces in camera names.
# Compatible with mawk (no nested arrays, no asorti).
sort -t"$(printf '\t')" -k1,1 -k2,2 "$RAW_FILE" | awk -F'\t' '
  $1 != prev_camera {
    if (prev_camera != "") printf "\n"
    printf "  %s\n", $1
    prev_camera = $1
    prev_color = ""
  }
  $2 != prev_color {
    printf "    - %s\n", $2
    prev_color = $2
  }
  END { if (prev_camera != "") printf "\n" }
'

echo "=== File Counts ==="
echo ""
cut -f1 "$RAW_FILE" | sort | uniq -c | sort -rn | while read -r count camera; do
  echo "  $camera: $count files"
done
