-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Tighten screentest_test_failures.error_message — was nullable, becomes NOT NULL DEFAULT ''.
--
-- The parser writers (parser/v1, parser/v2) always emit a non-empty Go string, so
-- the column has been effectively NOT NULL in practice. The schema never enforced it.
-- A test that omitted the column produced a NULL row, and pgx.RowToAddrOfStructByName
-- then panicked scanning NULL into the non-pointer string field
-- ParsedFailure.ErrorMessage.
--
-- Locking shape on a populated table: the failure classification steps
-- read screentest_test_failures continuously via Temporal activities. A naive
-- UPDATE-then-SET-NOT-NULL would take ACCESS EXCLUSIVE during the SET NOT NULL
-- scan and block those reads. Using ADD CONSTRAINT … NOT VALID + VALIDATE
-- CONSTRAINT lets the validation scan run under SHARE UPDATE EXCLUSIVE
-- (concurrent SELECT/INSERT/UPDATE OK), and Postgres 12+ then skips the scan
-- inside SET NOT NULL because the validated CHECK already proves the
-- invariant — so the ACCESS EXCLUSIVE window is only the brief metadata
-- update. Embedded Postgres pinned to 16.8.0 (see dbtest/embedded_pg.go);
-- prod is the same.

-- Step 1: Add the NOT NULL invariant as a NOT VALID CHECK. Metadata-only,
-- brief ACCESS EXCLUSIVE.
ALTER TABLE screentest_test_failures
    ADD CONSTRAINT screentest_test_failures_error_message_not_null
        CHECK (error_message IS NOT NULL) NOT VALID;

-- Step 2: Backfill any NULL rows so the VALIDATE in Step 3 succeeds.
-- Production parser invariant means zero rows match; UPDATE is a no-op write.
UPDATE screentest_test_failures SET error_message = '' WHERE error_message IS NULL;

-- Step 3: Validate the CHECK. SHARE UPDATE EXCLUSIVE — concurrent reads and
-- non-conflicting writes proceed during this scan, so classification Temporal
-- activities keep running.
ALTER TABLE screentest_test_failures
    VALIDATE CONSTRAINT screentest_test_failures_error_message_not_null;

-- Step 4: Future raw INSERTs that omit the column get '' (preserves test
-- fixtures like store_test.go and any ad-hoc psql).
ALTER TABLE screentest_test_failures
    ALTER COLUMN error_message SET DEFAULT '';

-- Step 5: Promote to NOT NULL on the column itself. Postgres 12+ uses the
-- validated CHECK to skip the table scan here; this is a metadata-only
-- ACCESS EXCLUSIVE.
ALTER TABLE screentest_test_failures
    ALTER COLUMN error_message SET NOT NULL;

-- Step 6: Drop the redundant CHECK — the column-level NOT NULL subsumes it.
ALTER TABLE screentest_test_failures
    DROP CONSTRAINT screentest_test_failures_error_message_not_null;

---- create above / drop below ----

ALTER TABLE screentest_test_failures
    ALTER COLUMN error_message DROP NOT NULL;

ALTER TABLE screentest_test_failures
    ALTER COLUMN error_message DROP DEFAULT;
