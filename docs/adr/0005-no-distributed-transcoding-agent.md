# No distributed transcoding agent (for now)

We considered deploying a transcoding agent on the laptop to handle formats the NAS cannot process. Rejected for now: the NAS can transcode HEVC 1080p with libx265 software encoding. A distributed agent adds significant complexity — job queue, network protocol, file transfer, reconnection, partial failure handling — for a need that hasn't been measured.

If NAS transcoding speed becomes a real problem, this can be revisited. The rule engine and sync logic are designed to be transport-agnostic.
