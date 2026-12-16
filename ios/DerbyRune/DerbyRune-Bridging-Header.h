#ifndef DERBY_RUNE_BRIDGING_HEADER_H
#define DERBY_RUNE_BRIDGING_HEADER_H

#include <stddef.h>
#include <stdint.h>
#include "../Include/DerbyView.h"

// Implemented by the derby-ios Rust static library. Swift calls this once on the
// main thread with the request ID, app-owned file path, and bounded metadata.
void derby_ios_attachment_source_finish(
    uint64_t request_id,
    int32_t status,
    const char *path,
    const char *filename,
    const char *media_type,
    uint64_t size
);

void derby_ios_background_put_finish(
    uint64_t task_id,
    int32_t status,
    const uint8_t *body,
    size_t len
);

#endif
