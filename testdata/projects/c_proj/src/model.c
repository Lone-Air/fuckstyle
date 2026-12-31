#include "model.h"
#include <string.h>

// COMMENT_MARKER_C_PROJ_MODEL_C: Global factor and WorkItem initializer
int global_factor = 3;

static uint64_t local_clamp(uint64_t val, uint64_t max_v) {
    return val > max_v ? max_v : val;
}

void init_work_item(WorkItem *out_item, int id_val, PriorityLevel prio, uint64_t units, const char *code) {
    out_item->item_id = id_val;
    out_item->priority = prio;
    out_item->base_units = local_clamp(units, 10000ULL);
    strncpy(out_item->code_name, code, sizeof(out_item->code_name) - 1);
    out_item->code_name[sizeof(out_item->code_name) - 1] = '\0';
}
