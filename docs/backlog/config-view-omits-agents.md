---
worth: yes
where: cmd/info.go:244
added: 2026-12-26
---

# one config view не показывает agents и пишет checkmodes

Раздела `agents` в выводе нет, хотя он прочитан и действует. Ключ `check-modes` напечатан как
`checkmodes`: у структур есть только тег `mapstructure`, а YAML берёт имя поля. Вывод нельзя вставить
обратно в `config.yaml`.
