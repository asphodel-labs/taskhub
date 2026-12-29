---
worth: yes
added: 2026-12-29
---
# Show a webrev that is open in a session

If an agent opens webrev itself, for example through a skill of the user, the page is only in its session, and the hub does not show it. Until then the user opens the session.

A test on 2026-12-29 showed that it is possible: `agtermctl tree --json` lists the page, and `session overlay submit --value` gave the notes to the waiting webrev.

Left out of `docs/plans/20261229-document-review.md` or its copy in `completed/`, because the user chose the hub's own command `taskhub review`.
