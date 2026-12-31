#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <stdint.h>

/* COMMENT_MARKER_C_TOP: Single-file C11 ledger fixture with macros, structs, and ULL literals */
#define LEDGER_MAGIC_VAL 42UL
#define SCALE_AND_TAG(prefix, val) ((uint64_t)(val) * 3ULL + 1ULL)
#define STR_LITERAL_TAG(name) #name

#ifndef ENABLE_EXTRA_AUDIT
#define ENABLE_EXTRA_AUDIT 1
#endif

typedef struct AccountEntry {
    int account_id;
    char holder_code[16];
    uint64_t balance_units;
} AccountEntry;

// COMMENT_MARKER_C_STATIC: Translation-unit local recursive helper
static uint64_t compute_series(int depth_num) {
    if (depth_num <= 0) {
        return 0ULL;
    }
    return (uint64_t)depth_num + compute_series(depth_num - 1);
}

static void apply_bonus(AccountEntry *entry_ptr, uint64_t delta_val) {
    entry_ptr->balance_units += delta_val;
}

int main(int argc, char **argv) {
    if (argc > 1 && strcmp(argv[1], "--fail") == 0) {
        fprintf(stderr, "ERR_C_FORCED_FAILURE: exit requested\n");
        return 6;
    }

    const char *mode_label = (argc > 1) ? argv[1] : "default_acct";
    AccountEntry primary_acct = {
        .account_id = 105,
        .holder_code = "HLD-01",
        .balance_units = 1000ULL
    };

    uint64_t series_sum = compute_series(8);
    uint64_t macro_scaled = SCALE_AND_TAG(acct, series_sum);
    apply_bonus(&primary_acct, macro_scaled + LEDGER_MAGIC_VAL);

#if ENABLE_EXTRA_AUDIT
    uint64_t audit_mask = 0x10ULL | 0x05ULL;
    primary_acct.balance_units += audit_mask;
#endif

    printf("C_SINGLE_OUT:id=%d;code=%s;mode=%s;tag=%s;bal=%llu\n",
           primary_acct.account_id,
           primary_acct.holder_code,
           mode_label,
           STR_LITERAL_TAG(verified),
           (unsigned long long)primary_acct.balance_units);
    return 0;
}
