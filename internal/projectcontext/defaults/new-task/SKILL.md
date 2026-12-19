---
name: new-task
description: Create a task on the correct Kamacu project when the user explicitly asks to add one, or for an out-of-scope follow-up found while working on another task. Also use when asked to start work on a newly created task.
---

# Create a Kamacu task

If the user asks to start work on a task you already created, go directly
to step 6 with its task ID.

1. Use the project ID the user supplied, or use the `find-project` skill to
   resolve it. For work spanning projects, create a task for each relevant
   project when the request calls for separate work.
2. Call Kamacu’s `list_tasks` with the project ID. Repeat for each sibling
   project in the same workspace where the work could also live. Check titles
   and descriptions for the same work.

   If you get `kamacu bridge: response exceeds 1048576 bytes`, search that
   board directly. Until `list_tasks` supports filtering, use this fallback
   with the project ID and one or more distinctive literal search terms.

   ```bash
   set -o pipefail
   curl -fsS "$KAMACU_HOOK_BASE/api/projects/<id>/tasks" |
     jq -r --args '
       .[] | (.title + " " + (.description // "") | ascii_downcase) as $text
       | select(any($ARGS.positional[] | ascii_downcase; . as $term | $text | contains($term)))
       | "\(.id) \(.status) \(.title)"' '<keyword1>' '<keyword2>'
   ```

   Inspect likely matches with `get_task`. If the check fails, report it
   and stop before creating a task. If an open task already covers the work,
   point the user to it and skip creation for that work. If a completed task
   is related, mention it in the new description and explain what remains.
3. Write a short imperative title and a description that another agent can
   use without this conversation. Include the problem, relevant files or
   links, and observable completion criteria. Include scope limits the user
   gave.
4. Call `list_project_context` with `project_id` and `view: "dynamic"` for
   each destination. Stop on discovery failure. Use the returned mode.

   - In `dynamic` mode, Kamacu includes Always items automatically. Choose
     only additional skills and memories from `items` using the request,
     title, description and expected work. Honor explicit choices. Make the
     choice yourself unless an ambiguity matters. Skip the question entirely
     when there are no options. Send the exact chosen IDs in `dynamic_context`
     and the returned `revision` in `context_revision`. Use `[]` when none
     apply. Omit `context`. If a request would exclude an Always item, check
     `get_context_policy` for the project and explain the rule before creation.
   - In `legacy` mode, omit `context` for defaults. For explicit changes,
     call `list_project_context` without `view`. Start with every ID marked
     `default: true`, apply the requested changes and keep at most one version
     of each skill. Pass the full list as `context`. Use `[]` only for an
     exactly empty context. Omit both dynamic fields.
   - On an older server without the mode or view, verify the legacy catalog
     before using the legacy contract. Never send new fields to an older server.
5. Call `create_task` with `project_id`, `title`, `description` and the fields
   from step 4. On a confirmed stale selection or `selection_required`, refresh
   discovery once, reconsider the choices and retry. If creation is uncertain,
   check the board before retrying. Report the task ID, title, project, context
   counts and any `context_error`. Report the shared `project_folder` when
   present, otherwise report `worktree_path` or `worktree_error`. Stop here
   unless the user asks to start work.
6. Only when asked to start work, call `start_task_agent` once with
   `task_id` and `send_description: true`. If the description is blank,
   ask for it. Claim delivery only for `prompt_delivery: delivered`.
   Otherwise report the result and any session ID. Never resend the prompt
   or write to an already running session.
