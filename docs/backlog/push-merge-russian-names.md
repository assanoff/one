---
worth: yes
where: cmd/push.go:87
added: 2026-12-29
---

# push --merge не понимает русские имена объектов

`--merge Справочник.Товары` – отказ «в .cf нет объектов», хотя так объект назван в отчётах Конфигуратора, а
`one cfg merge --take` принимает оба языка.

Нужно: `platform.ObjectName` для имён `--merge`, как в `objectNames`.
