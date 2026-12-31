#include "model.h"

/* COMMENT_MARKER_C_PROJ_UTILS_C: Hashing helper with unit-local static helper */
static uint64_t local_clamp(uint64_t val, uint64_t min_v) {
    return val < min_v ? min_v : val;
}

uint64_t checksum_bytes(const char *text_ptr, size_t length_val) {
    uint64_t acc = 5381ULL;
    for (size_t idx = 0; idx < length_val; idx++) {
        unsigned char ch = (unsigned char)text_ptr[idx];
        acc = ((acc << 5) + acc) + (uint64_t)ch;
    }
    return local_clamp(acc % 100000ULL, 10ULL);
}
