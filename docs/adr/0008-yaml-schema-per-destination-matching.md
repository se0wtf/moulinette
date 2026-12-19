# YAML schema: per-destination rule matching with generic exiftool fields

## Rule matching model

For each source video and each destination:
1. Find the first rule (top to bottom) whose `match` conditions match the video's exiftool metadata AND whose `destinations` list includes this destination.
2. If found: apply the rule's filters (LUT by color mode, denoise by ISO) on top of the default transcode params. Fields not overridden by the rule inherit from `default`.
3. If no rule matches for this destination:
   - If `settings.transcode_only_matched: true` (default): skip the video for this destination.
   - If `settings.transcode_only_matched: false`: apply the `default` block.

## Match semantics

Match conditions use **generic exiftool field names** — any field exiftool can extract can be matched on. No hardcoded field names in the schema.

```yaml
match:
  - Make: "GoPro"
    Model: "HERO13 Black"    # AND within one entry: both must match
  - Make: "DJI"               # OR between entries: any entry matching wins
```

- **Within one `-` entry**: all fields must match (AND)
- **Between `-` entries**: any entry matching wins (OR)
- **Field values**: exact string match, case-insensitive. Numeric comparison supported with suffixes: `"800+"` (>= 800), `"800-"` (<= 800).

## Filter semantics

Filters also use generic exiftool field names for conditions. Action keys are distinguished from condition keys by a known list in code (`apply_lut`, `apply_noise_reduction`, etc.) — everything else is treated as an exiftool field condition.

```yaml
filter:
  match:
    - ColorMode: "GPLOG2"
      apply_lut: "./luts/gopro-gplog2-to-rec709.cube"
    - ColorMode: "GP-Log"
      apply_lut: "./luts/gopro-gplog-to-rec709.cube"
    - ISO: "800+"
      apply_noise_reduction: true
```

- **Camera match, no filter match**: rule still wins. Default transcode params apply, no filters.
- **Multiple filters match**: all compatible actions apply. A color filter (LUT) and an ISO filter (denoise) can both fire on the same video. Two LUT filters matching the same video is a config error (reject at validation).
- **Missing metadata field**: condition evaluates false (no match for that filter).
- **Numeric threshold `800+`**: inclusive (value >= 800). For variable-ISO clips, use the maximum ISO across the clip.
- **Unknown color profile**: log error, skip the video, preserve existing outputs. Never silently apply no-LUT.

## Inheritance

Rules inherit unset fields from `default`: transcode params (codec, resolution, crf, audio), keep_* flags, container format. Explicit `false` values in rules override default `true` values.

## Collision handling

If two source files in the same directory share the same basename with different extensions, log an error and skip both. No dynamic output path mapping. Output filename is always `basename + container_extension`.

## Dry-run

Shows the resolved rule, applied filters, output path, and deletion decisions for each file and each destination. Unmatched videos are shown as "skipped" (when `transcode_only_matched: true`) or "default" (when `false`).
