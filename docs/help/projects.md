# Projects

Projects keep related chats and files together. Chats outside a project are "quick chats".

## One project, one server

Each project lives on one server at a time, so two servers never edit the same files.

- When you create a project you can pick a server, or leave it on **Auto**. With Auto, Synus picks a server when the first task starts and then keeps the project there.
- Project files live on that server in `~/synus/projects/<project-name>/`.
- To move a project, change its server in the project settings. You can only do this while none of its tasks are running.

## Shared memory

Memory is shared across all your servers and Synus itself. Your messages and short summaries of finished tasks are remembered, and the most relevant pieces are given to the agent on each new task. So any server can pick up where another left off.

## Queueing

A project runs one task at a time. If you send another message while a task is running, the new task waits as **queued** and starts when the first one finishes. Quick chats don't queue.

## Handing work to another server

While working, the agent can hand a sub-task to another of your servers, for example to run something in parallel. The sub-task shows up under the main task. When it finishes, its result goes back to the main task.

Handing off work never moves the project. Limits: up to 8 open sub-tasks per task, and sub-tasks can go at most 3 levels deep.

## Deleting a project

Deleting a project keeps its chats. They become quick chats.
