-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add indexes for screentest history bridge queries
--
-- The history bridge changes introduced queries that join screentest_history and
-- screentest_runs on run_id and workflow_id respectively. These indexes
-- support the history bridge queries used in GetTests and
-- GetSummariesForWorkflow methods.
--
-- Without these indexes, queries perform sequential scans on every page load
-- of the failures and status pages.

CREATE INDEX IF NOT EXISTS idx_screentest_history_run_id ON screentest_history(run_id);
CREATE INDEX IF NOT EXISTS idx_screentest_runs_workflow_id ON screentest_runs(workflow_id);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_runs_workflow_id;
DROP INDEX IF EXISTS idx_screentest_history_run_id;
