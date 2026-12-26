---
worth: yes
added: 2026-12-26
---

# Справка молчит, что mcp serve мешает deploy --update-db

Соединение `one mcp serve` держит базу, и `one deploy --update-db` на ней не проходит. Об этом сказано в
`docs/`, а в справке `mcp serve` и `deploy` – нет.
