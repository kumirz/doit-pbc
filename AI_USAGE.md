# How AI tools were used

> **DRAFT: the author must edit this to reflect their own role before submitting.** Claude wrote this draft; only the author can say what they decided, checked and rewrote.

**Tool:** Claude Code (Anthropic), running Claude Opus 5.5 in a terminal session, with web search for vendor documentation.

**What it was used for**
- **Research:** Salesforce Change Data Capture (event headers, GAP and overflow events, `changeOrigin`), Salesforce REST error codes, HubSpot CRM v3 batch APIs, webhooks and rate limits.
- **Design:** drafting DESIGN.md from the brief, then trimming it from about 10,000 words to about three pages, with mapping tables and flow diagrams in appendices.
- **Study material:** an interactive explainer of the Salesforce and HubSpot adapters, used to prepare for the follow-up discussion. It is not part of the submission.
- **Code and tests:** a short spec and an eight-task plan were written first, then executed task by task, test first. Each task was committed separately, so the history shows the order.

**What the author decided** *(author: confirm, correct or replace each line)*
- Scope: Go, SQLite, and closed-won as the end-to-end flow; lead creation designed but not built.
- The ownership table, the lifecycle rule (marketing can qualify, only a deal makes a customer), and what was cut.
- *(author: which parts of DESIGN.md you rewrote, which decisions you changed, which code you read line by line)*

**How the output was checked**
- Every behaviour claimed in the README has an automated test; tests were watched failing before the code that passes them existed, and several were checked by breaking the code on purpose.
- Wiring the real adapters together caught two defects the per-package tests missed (duplicate companies on linked records, and late echoes treated as human edits); both were fixed with failing tests first.
- **Not checked:** vendor facts. Everything about how Salesforce and HubSpot behave comes from documentation as summarised by the AI, not from a real org or portal. DESIGN Appendix B.3 lists what to verify first.
