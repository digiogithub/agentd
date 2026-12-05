---
created_at: 2026-12-05T20:37:59.941461763Z
updated_at: 2026-12-05T20:37:59.941461763Z
tags:
    - fix
    - daemon
    - upload
---
# Upload: the content decides the stored extension (2026-12-05)

Builds on [[chat-image-upload]] and the upload op described in AGENTS.md "Uploads".

## Problem
José could not upload a phone screenshot from agentd-app: the daemon answered `upload: content is not a png image`. The app picks images with image_picker (`maxWidth`/`maxHeight` 2048, `imageQuality` 85), which re-encodes the picture as JPEG, but it takes the extension from the file name (`screenshot.png`). The daemon checked the bytes against the declared `ext` and refused the mismatch.

## Change
- `internal/daemon/upload.go` `uploadOp`: `ext` is only a hint. It is kept when it is one of `proto.UploadExts` and matches the signature; otherwise `imageKind(data)` (png, jpg, gif, webp by magic bytes) gives the stored extension. Data that is none of those images is `invalid` ("content is not an image (png, jpg, jpeg, webp, gif)"). An unknown `ext` (e.g. `heic` with JPEG bytes, or `PNG`) is no longer refused by itself.
- `internal/proto/upload.go`: comments of `UploadExts` / `UploadArgs`.
- `AGENTS.md` "Uploads": new rule.
- Tests `internal/daemon/upload_test.go`: `TestUploadContentDecidesExt` (png name + JPEG → .jpg, heic → .jpg, PNG/jpg name + PNG → .png, jpeg kept, gif name + WebP → .webp); `TestUploadRejects` now refuses non-image content.

## App side
Delegated to the agentd-app agent (message #2926): derive the extension from the bytes in every upload path, so it also works with daemons <= 0.18.1, which still refuse the mismatch.

## Verified
`go vet`, gofmt, `go test -race ./internal/daemon/ ./internal/proto/ ./internal/desktopui/...` (only the known local-only `TestChatFromClaudeTranscript` fails).
