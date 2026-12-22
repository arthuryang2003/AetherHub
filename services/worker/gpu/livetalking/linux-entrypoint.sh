#!/bin/sh
# Fixed local Linux compute payload. No TLS credentials, discovery or provider SDK.
set -eu
if [ "$#" -ne 0 ]; then
    printf '%s\n' 'unexpected Linux media arguments' >&2
    exit 2
fi
umask 077
# The separate supplier watchdog is still mandatory. GNU timeout owns the
# process group; SIGKILL escalates at 29.5s, covering children and blocked pipes.
# Always use exec (not an intermediate shell), no --foreground or detached processes.
exec /usr/bin/timeout --signal=TERM --kill-after=0.5s 29s \
    /opt/media-venv/bin/python -I -u -B /opt/media/engine.py \
    --renderer /opt/media/bin/avatar-t4 \
    --voice /opt/media/voice/bin/espeak-ng --voice-data /opt/media/voice/share
