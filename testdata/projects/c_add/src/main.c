#include "engine.h"
#include "bonus.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

/* COMMENT_MARKER_C_ADD_MAIN_C: Updated entrypoint calling newly added bonus module */
static void trim_trailing_ws(char *buf_ptr) {
    size_t len = strlen(buf_ptr);
    while (len > 0 && (buf_ptr[len - 1] == '\n' || buf_ptr[len - 1] == '\r' || buf_ptr[len - 1] == ' ')) {
        buf_ptr[--len] = '\0';
    }
}

int main(int argc, char **argv) {
    if (argc > 1 && strcmp(argv[1], "--fail") == 0) {
        fprintf(stderr, "ERR_C_PROJ_FAIL: forced abort\n");
        return 13;
    }

    char seed_buf[64] = "FALLBACK";
    FILE *seed_fp = fopen("data/seed.txt", "r");
    if (seed_fp != NULL) {
        if (fgets(seed_buf, sizeof(seed_buf), seed_fp) != NULL) {
            trim_trailing_ws(seed_buf);
        }
        fclose(seed_fp);
    }

    WorkItem items[3];
    init_work_item(&items[0], 1, PRIORITY_LOW, 25ULL, "ALPHA");
    init_work_item(&items[1], 2, PRIORITY_MEDIUM, 40ULL, "BETA");
    init_work_item(&items[2], 3, PRIORITY_HIGH, 60ULL, "GAMMA");

    uint64_t total_score = aggregate_batch(items, 3);
    uint64_t boosted_score = apply_tier_bonus(&items[2], total_score);
    uint64_t seed_tag = checksum_bytes(seed_buf, strlen(seed_buf));

    char summary_buf[160];
    format_summary_line(summary_buf, sizeof(summary_buf), seed_buf, boosted_score, seed_tag);
    printf("C_PROJ_ADD_OUT:%s\n", summary_buf);
    return 0;
}
