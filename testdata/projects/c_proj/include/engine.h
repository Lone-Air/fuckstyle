#ifndef C_PROJ_ENGINE_H
#define C_PROJ_ENGINE_H

#include "model.h"

// COMMENT_MARKER_C_PROJ_ENGINE_H: Scoring engine API
uint64_t compute_item_score(const WorkItem *item_ptr);
uint64_t aggregate_batch(const WorkItem *items_arr, size_t count_val);
void format_summary_line(char *buf_out, size_t buf_cap, const char *seed_str, uint64_t total_score, uint64_t tag_val);

#endif
