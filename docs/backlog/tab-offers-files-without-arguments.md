---
worth: maybe
where: cmd/complete.go
added: 2026-12-29
---

# Команды без аргументов по Tab предлагают файлы

`one platform list <Tab>`, `one base dump <Tab>`: аргументов у команды нет, а оболочка предлагает файлы
каталога. Нужно: `ShellCompDirectiveNoFileComp` у всех команд с `args(0, 0)`.
