---
worth: yes
added: 2026-12-26
---

# Справка молчит, что mcp serve мешает load --update-db

Соединение `one mcp serve` держит базу, и `one load --update-db` на ней не проходит. Об этом сказано в
`docs/`, а в справке `mcp serve` и `load` нет.
