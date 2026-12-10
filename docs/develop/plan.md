# Planning guidelines

- If the request is ambiguous, work with the user to turn the idea into a precise desired outcome with verifiable acceptance criteria.
- Propose the smallest maintainable solution and identify affected files.
- Create tickets in `docs/develop/tickets/` using the format specified in `docs/develop/tickets/template.md`. Use `<xxx>-<short-description>` as the filename. Specify line ranges when safe to keep implementers context sane.
- Write failing acceptance tests for the ticket's acceptance criteria. They test behavior through public interfaces, not implementation details. List them in the ticket's `Acceptance tests` section. Write stubs for the tested interfaces.
- If visual or interaction tests are needed, write those as a verification checklist for the user to run.
- Create the branch ticket/<xxx>-<short-description> from main and commit the ticket and its acceptance tests there.
