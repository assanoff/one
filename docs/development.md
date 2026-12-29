# Разработка one

Нужны Go 1.27, git и make. Платформа 1С для сборки и тестов не нужна.

```sh
make build      # bin\one.exe
make install    # go install в GOBIN
make test
make check      # формат, vet, линтер, тесты: всё, что должен пройти коммит
```

| Каталог | Что в нём |
|---|---|
| `cmd/` | команды, вывод, коды возврата |
| `config/` | настройки, проекты, выбор базы |
| `project/` | проект: `deploy`, `release`, проверка модулей, роли |
| `prod/` | `init`, `diff` и `pull`: сверка с `.cf` рабочей базы |
| `platform/` | запуск `1cv8.exe`, служебные базы |
| `data/`, `mcpserver/` | данные через COM и MCP |
| `ib/`, `ext/` | файловые базы, расширения |
| `com/` | вызовы COM-коннектора: общее для `data/` и `cluster/` |
| `agent/` | агент: операции, ключи, API, страница |
| `cluster/` | сеансы и запрет входа: кластер через COM-коннектор |
| `git/` | вызовы git |
| `trace/` | `--debug` и общий способ скрывать пароли и ключи |

Интерфейс команд следует [CLI Style](https://cli.style/). Новая команда или флаг попадает в
[commands.md](commands.md) и на страницу своей темы, новый файл или каталог – в [files.md](files.md).

## Выпуск версии

Версия – тег `vX.Y.Z`, его ставит [rel](https://pkg.go.dev/github.com/assanoff/cmd/rel) по
сообщениям коммитов:

```sh
rel changes          # коммиты после последней версии
rel --dry-run auto   # все проверки, ничего не меняя
rel auto             # тег и push
```

По тегу GitHub Actions собирает `one.exe` и кладет его с контрольной суммой на страницу выпусков:
[release.yml](../.github/workflows/release.yml).

Подробно: [CLAUDE.md](../CLAUDE.md).
