---
name: new-task
description: Create a task on the correct Kamacu project when explicitly requested, or start work on a newly created task.
---

# Create a Kamacu task

If the user asks to start work on a task you already created, go directly
to step 6 with its task ID.

1. Use the project ID the user supplied, or use the `find-project` skill to
   resolve it. For work spanning projects, create a task for each relevant
   project when the request calls for separate work.
2. Call Kamacu’s `list_tasks` with the project ID and check titles and
   descriptions for the same work. If an open task already covers it, point
   the user to that task. If a completed task is related, mention it in the
   new description and explain what remains.
3. Write a short imperative title and a description that another agent can
   use without this conversation. Include the problem, relevant files or
   links, and observable completion criteria. Include scope limits the user
   gave.
4. Call `list_project_context` for the project. Select the skills and memories
   relevant to the task from their descriptions and scopes. Honor explicit user
   choices. Choose at most one version of each skill. Pass the selected IDs
   as `context`, including `[]` for none. Omit it when the user requests defaults.
5. Call `create_task` with the selection, `project_id`, `title` and
   `description`. Report the task ID, title, project, `worktree_path` or
   `worktree_error`, and any `context_error`. If creation is uncertain, check
   the board before retrying. Stop here unless the user asks to start work.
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
