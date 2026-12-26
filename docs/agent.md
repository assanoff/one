# Агент на сервере 1С

Агент – тот же `one.exe`, который работает службой Windows на сервере 1С. Через него one делает то,
чего не может с вашей машины: читает данные серверных баз, выгружает `.cf` и `.dt`, доставляет
выпуск, управляет сеансами. Доступ – по HTTPS с ключом.

Без агента one полностью работает с файловыми базами на вашей машине.

## Установка на сервере

Понадобятся: права администратора Windows, пользователь 1С для чтения данных, учётная запись
Конфигуратора каждой базы и адреса, с которых к агенту будут обращаться.

**1. Программа.** Скопируйте свой `one.exe` (`where.exe one`) в `C:\Program Files\one\` на сервере.
Дальше команды выполняются там, в PowerShell от имени администратора.

**2. Настройки и сертификат.**

```powershell
cd "C:\Program Files\one"
.\one agent init --host 1c.example.com
```

Команда создаёт `C:\ProgramData\one` и печатает отпечаток сертификата. Запишите его: он нужен в
шаге 7.

**3. Базы.** Заполните `C:\ProgramData\one\agent.yaml`:

```yaml
listen: :3230
allow-from: [127.0.0.1/32, "::1/128", 192.0.2.0/24]   # эта машина и сеть офиса или VPN
allow-prod-writes: false
bases:
  shop-prod:
    ref: shop                                          # имя базы в кластере
    role: prod
    data: {user: ro, password: file:secrets\ro.txt}
    admin: {user: Админ, password: file:secrets\shop-admin.txt}
```

Пароли кладут в файлы каталога `C:\ProgramData\one\secrets`.

**4. Брандмауэр.** Откройте порт только своей сети:

```powershell
New-NetFirewallRule -DisplayName "one agent" -Direction Inbound -Protocol TCP `
  -LocalPort 3230 -RemoteAddress 192.0.2.0/24 -Action Allow
```

**5. Служба.**

```powershell
.\one agent install
.\one agent status      # отвечает ли, отпечаток, базы
```

**6. Ключ** – каждому свой. Он печатается один раз:

```powershell
.\one agent user add alice --scope read,act --bases '*'
```

**7. На своей машине** подключите агента и сверьте отпечаток с шагом 2:

```sh
one agent trust srv1 https://1c.example.com:3230
```

Ключ положите в переменную окружения `ONE_AGENT_KEY_SRV1`, а базу опишите в `config.yaml`:

```yaml
bases:
  shop-prod: {agent: srv1, role: prod}
```

**8. Проверка:**

```sh
one query -b shop-prod "ВЫБРАТЬ 1"
```

## Что можно через агента

Команды те же, база – с `agent:` в настройках.

| Команда | Право ключа | На рабочей базе |
|---|---|---|
| `query`, `metadata`, `describe` | `read` | да |
| `cfg dump` | `read` | да |
| `base dump` | `act` | с `prod-act` |
| `cfg load` | `act` | нет, вместо неё `push` |
| `push`, `run` | `act` | с `prod-act`, `allow-prod-writes: true` и `--allow-prod` |
| `exec`, `call` | `act` | никогда |
| `cluster session list` | `read` | да |
| `cluster session kill`, `cluster lock`, `cluster unlock` | `act` | с `prod-act` и `--allow-prod` |

`base restore` через агента не работает.

## Ключи

```powershell
.\one agent user list
.\one agent user add bot --scope read --bases '*-prod' --expires 90d
.\one agent user rotate alice     # новый ключ, старый перестаёт работать
.\one agent user revoke alice     # отозвать сразу
```

Права: `read` – чтение и выгрузка `.cf`; `act` – изменения, кроме рабочих баз; `prod-act` – изменения
рабочих баз; `metrics` – только метрики. Ключами управляют только на самом сервере.

## Сеансы и запрет входа

```sh
one cluster session list -b shop-prod
one cluster lock -b shop-prod --allow-prod --message "Обновление до 23:00" --code upd --jobs
one cluster session kill -b shop-prod --allow-prod
one cluster unlock -b shop-prod --allow-prod --jobs
```

Агент работает с кластером через `rac`, поэтому на сервере службой должен работать `ras`. Его адрес –
`cluster: {ras: "localhost:1545"}` в `agent.yaml`; там же администратор кластера, если он задан.
Проверено тестами, на настоящем кластере – ещё нет: начните с `session list` и тестовой базы.

## Все ключи `agent.yaml`

| Ключ | Что это | Умолчание |
|---|---|---|
| `listen` | адрес и порт | `:3230` |
| `allow-from` | сети, с которых принимаются запросы | обязателен |
| `platform` | версия платформы | самая новая с Конфигуратором |
| `allow-prod-writes` | разрешить `push` и `run` на рабочих базах | `false` |
| `cluster` | `ras`, `rac`, `name`, `user`, `password` | `ras: localhost:1545` |
| `limits` | `idle-close` 5m, `queue-wait` 30s, `rows` 1000, `timeout` 60s | – |
| `bases.<имя>.ref`, `server` | имя в кластере и сервер | `server: localhost` |
| `bases.<имя>.file` | каталог, если база файловая | – |
| `bases.<имя>.role` | `prod`, `data`, `dev`, `scratch` | `prod` |
| `bases.<имя>.data` | пользователь для чтения данных | `user: ro` |
| `bases.<имя>.admin` | пользователь для Конфигуратора и запрета входа | – |

После правки перезапустите службу: `Restart-Service one-agent`.

## Веб-интерфейс, API и MCP

- **Веб-интерфейс** – `https://1c.example.com:3230/`, вход ключом: базы, сеансы, операции, запросы,
  файлы, журнал.
- **API** – `/v1/…`, описание – `/v1/openapi.json`. Ключ передаётся в заголовке
  `Authorization: Bearer <ключ>`.
- **MCP** для ИИ-агента – `/mcp` или `/mcp/<база>`, только чтение.
- **Метрики** для Prometheus – `/metrics`, ключ с правом `metrics`.

## Обновление и удаление

```powershell
Stop-Service one-agent      # затем замените one.exe
Start-Service one-agent

.\one agent uninstall       # каталог C:\ProgramData\one остаётся
```

Где лежат файлы агента: [files.md](files.md#агент-на-сервере). Каждый вызов записан в `audit.jsonl`.
Если служба не запускается, смотрите `agent.log` и журнал Windows «Приложение», источник `one-agent`.
