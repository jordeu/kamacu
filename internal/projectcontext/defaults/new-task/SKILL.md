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
4. Omit `context` from `create_task` to keep all project defaults unless the
   user names skills or memories to add or leave out. For explicit changes,
   call `list_project_context` for the project. Start with every ID marked
   `default: true`, apply only the requested changes, and keep at most one
   version of each skill. Pass the full resulting list as `context`. Use
   `[]` only when the user’s choices leave no context.
5. Call `create_task` with `project_id`, `title` and `description`, including
   `context` only as directed in step 4. Report the task ID, title, project,
   `worktree_path` or `worktree_error`, and any `context_error`. If creation
   is uncertain, check the board before retrying. Stop here unless the user
   asks to start work.
6. When asked to start work, **start the agent and send the task description
   as its first prompt** using Kamacu MCP.
   - Use the saved `description` from the creation result. On a follow-up
     request or if the field is missing, call `get_task` with `task_id`.
     If the description is blank, ask for it before starting.
   - Call `start_task_agent` with `task_id`. Use the returned `id` as
     `session_id`. If already running, use `list_sessions` with `task_id`
     to locate that task’s running `agent` session.
   - Poll `get_session_output` with `session_id` briefly, decoding its base64
     `output`. Wait for the agent’s initial input prompt. If work has already
     started, skip the send. If startup is blocked or you cannot tell whether
     this is the first prompt, report the session ID and what you observed.
   - Call `send_session_message` once with `session_id` and the full saved
     `description` verbatim as `message`, preserving formatting and links.
   - A positive `bytes_written` confirms the terminal write. Check session
     output for agent activity before claiming work began. If delivery is
     uncertain, report it without resending the prompt.
