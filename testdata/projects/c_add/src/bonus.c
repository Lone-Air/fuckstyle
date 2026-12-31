#include "bonus.h"
#include "engine.h"

// COMMENT_MARKER_C_ADD_BONUS_C: Calls existing global_factor and compute_item_score
uint64_t apply_tier_bonus(const WorkItem *item_ptr, uint64_t base_total) {
    uint64_t item_score = compute_item_score(item_ptr);
    return base_total + item_score + (uint64_t)global_factor * 10ULL;
}
