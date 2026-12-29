# agent: агент на сервере 1С

| Файл | Что это |
|---|---|
| [agent.yaml](agent.yaml) | все настройки агента с пояснениями |
| [deliver.ps1](deliver.ps1) | обновление рабочей базы от коммита до открытого входа |
| [api.md](api.md) | каждая операция агента через curl |

Как поставить агента на сервер, описано в [docs/agent.md](../../docs/agent.md).

## Попробовать на своей машине

Сервер 1С для этого не нужен: агент обслуживает и файловые базы. Понадобятся проект из
[shop](../shop/) и зарегистрированный COM-коннектор (`one platform com`).

База из выпуска в роли рабочей, каталог агента и ключ (из каталога проекта `shop`):

```sh
one base create C:/1C/bases/shop-test --from "$(one release)"
one agent init --agent-dir C:/1C/agent-try --listen 127.0.0.1:3230
cat > C:/1C/agent-try/agent.yaml <<'YAML'
listen: 127.0.0.1:3230
allow-from: [127.0.0.1/32]
bases:
  shop-test: {file: 'C:\1C\bases\shop-test', role: dev}
YAML
export ONE_AGENT_KEY_TRY=$(one agent user add me --scope read,act --bases '*' --agent-dir C:/1C/agent-try)
```

Запустите агента в другом окне и не закрывайте его:

```sh
one agent serve --agent-dir C:/1C/agent-try
```

Подключите его: `trust` покажет отпечаток и допишет `config.yaml`. Базу добавьте туда же, в `bases`:

```sh
one agent trust try https://127.0.0.1:3230
```

```yaml
bases:
  shop-test: {agent: try, role: dev}
```

Измените что-нибудь, закоммитьте и доставьте:

```sh
one query -b shop-test 'ВЫБРАТЬ Наименование ИЗ Справочник.Товары'
sed -b -i 's/Остаток товара на сейчас/Остаток товара на складе/' CommonModules/УчетТоваров/Ext/Module.bsl
git commit -am "Комментарий к остатку"
one deploy --update-db && one release
one push shop-test                       # в основную конфигурацию
one cfg diff shop-test                   # что изменит F7
one cfg rollback -b shop-test            # передумали
```

Страница агента: <https://127.0.0.1:3230/>, вход тем же ключом. Браузер предупредит о сертификате: он
свой, сверьте отпечаток.

Убрать за собой: `Ctrl+C` в окне агента, потом удалить каталоги `C:/1C/bases/shop-test` и
`C:/1C/agent-try` и записи в `config.yaml`.

## Рабочая база

[deliver.ps1](deliver.ps1) работает с серверной базой: вход в файловую закрыть нельзя. Запускайте его в
каталоге проекта:

```powershell
powershell -ExecutionPolicy Bypass -File C:\1C\deliver.ps1 -Base shop-prod -Message "Обновление до 23:00"
```

Ключу нужны права `read`, `act` и `prod-act`, а агенту `allow-prod-writes: true`. Пока скрипт ждет F7,
вход закрыт. Если закрыть его окно крестиком, вход так и останется закрытым, откройте его сами:
`one cluster unlock -b shop-prod --allow-prod --jobs`.
