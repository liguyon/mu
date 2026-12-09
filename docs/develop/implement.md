## Implementation guidelines

- Check out the ticket's branch: ticket/<number>-<short-description>.
- Treat the ticket's acceptance tests as read-only. If one is wrong or contradicts the criteria, stop and flag it instead of editing it; record the resolution in the ticket's Decisions.
- Implement the ticket, writing unit tests as needed for your own design.
- Record every implementation decision required to resolve unspecified behavior in the assigned ticket.
- Run `make fmt`, `make check` before committing.
- Commit the implementation, unit tests, and any ticket updates.
