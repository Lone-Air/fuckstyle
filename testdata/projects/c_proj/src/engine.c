#include "engine.h"
#include <stdio.h>
#include <string.h>

// COMMENT_MARKER_C_PROJ_ENGINE_C: Batch scoring implementation
uint64_t compute_item_score(const WorkItem *item_ptr) {
    uint64_t prio_mult = (uint64_t)item_ptr->priority;
    uint64_t name_tag = checksum_bytes(item_ptr->code_name, strlen(item_ptr->code_name));
    return (item_ptr->base_units * prio_mult * (uint64_t)global_factor) + MODEL_BASE_BONUS + (name_tag % 97ULL);
}

uint64_t aggregate_batch(const WorkItem *items_arr, size_t count_val) {
    uint64_t total_acc = 0ULL;
    for (size_t idx = 0; idx < count_val; idx++) {
        total_acc += compute_item_score(&items_arr[idx]);
    }
    return total_acc;
}

void format_summary_line(char *buf_out, size_t buf_cap, const char *seed_str, uint64_t total_score, uint64_t tag_val) {
    snprintf(buf_out, buf_cap, "seed=%s;total=%llu;tag=%llu",
             seed_str,
             (unsigned long long)total_score,
             (unsigned long long)tag_val);
}
