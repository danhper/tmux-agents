#!/usr/bin/env python3
"""Fast-forward parts of an asciicast v2 recording.

Usage: retime.py <in.cast> <segments> <out.cast>

<segments> has one "<seconds> <speed>" line per change, with seconds measured
from the start of the recording: from that point on, playback runs at
<speed>x until the next line. Real agents spend most of their time thinking,
so demo/record.sh marks those stretches to play faster.
"""
import json
import sys


def main(src, segments_path, dst):
    with open(segments_path) as f:
        segments = sorted((float(t), float(s)) for t, s in (line.split() for line in f if line.strip()))
    if not segments or segments[0][0] > 0:
        segments.insert(0, (0.0, 1.0))

    def warp(t):
        out = 0.0
        for i, (start, speed) in enumerate(segments):
            end = segments[i + 1][0] if i + 1 < len(segments) else float("inf")
            if t <= start:
                break
            out += (min(t, end) - start) / speed
        return out

    with open(src) as f:
        header, *events = f.read().splitlines()
    with open(dst, "w") as f:
        f.write(header + "\n")
        for line in events:
            event = json.loads(line)
            event[0] = round(warp(event[0]), 6)
            f.write(json.dumps(event, ensure_ascii=False) + "\n")


if __name__ == "__main__":
    main(*sys.argv[1:])
