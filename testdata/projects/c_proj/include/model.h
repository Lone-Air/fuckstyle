#ifndef C_PROJ_MODEL_H
#define C_PROJ_MODEL_H

#include <stdint.h>
#include <stddef.h>

/* COMMENT_MARKER_C_PROJ_MODEL_H: Shared domain types and external factor */
#define MODEL_BASE_BONUS 15ULL

typedef enum PriorityLevel {
    PRIORITY_LOW = 1,
    PRIORITY_MEDIUM = 2,
    PRIORITY_HIGH = 4
} PriorityLevel;

typedef struct WorkItem {
    int item_id;
    PriorityLevel priority;
    uint64_t base_units;
    char code_name[24];
} WorkItem;

extern int global_factor;

void init_work_item(WorkItem *out_item, int id_val, PriorityLevel prio, uint64_t units, const char *code);
uint64_t checksum_bytes(const char *text_ptr, size_t length_val);

#endif
