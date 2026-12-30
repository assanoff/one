# Агент через curl

Все, что умеет one через агента, доступно и по HTTPS: из CI, из скрипта на Linux, из своей программы.
Полное описание: `GET /v1/openapi.json`.

## Подключение

```sh
A=https://1c.example.com:3230
export ONE_KEY=one_k1_...               # ключ от one agent user add
PIN='sha256//...'                       # на странице агента Обзор, раздел "Как команда"

api() { curl -sS -k --pinnedpubkey "$PIN" -H "Authorization: Bearer $ONE_KEY" "$@"; }
```

Сертификат у агента свой, поэтому `-k`, а подлинность проверяет `--pinnedpubkey`: с чужим сертификатом
curl не соединится. Тело с кириллицей передавайте через stdin (`-d @-`): из аргумента curl в Windows
читает его в кодировке ANSI, и агент получит вопросительные знаки.

## Чтение: право `read`

```sh
api $A/v1/info                                            # версия, базы, мои права
api $A/v1/bases                                           # базы: роль, соединение, последний .cf
printf %s '{"text": "ВЫБРАТЬ Код, Наименование ИЗ Справочник.Товары", "limit": 10}' |
  api $A/v1/data/shop-prod/query -d @-
api "$A/v1/data/shop-prod/metadata?kind=Catalog"
printf %s Catalog.Товары | api -G $A/v1/data/shop-prod/describe --data-urlencode name@-
api "$A/v1/cluster/sessions?base=shop-prod"               # сеансы
api "$A/v1/cluster/connections?base=shop-prod"
api $A/v1/cluster/processes
api "$A/v1/cluster/lock?base=shop-prod"                   # закрыт ли вход; кода в ответе нет
api "$A/v1/audit?since=24h&base=shop-prod"                # журнал вызовов
```

## Операции

Все, что идет дольше запроса или что-то меняет, выполняется как операция. `POST /v1/ops` отвечает сразу, дальше ее
лог читают потоком, пока она идет, а итог берут в конце:

```sh
op() {                                                    # запустить, показать лог и итог
  local r id
  r=$(printf %s "$1" | api $A/v1/ops -d @-)
  id=$(printf %s "$r" | sed -n 's/^  "id": "\(op_[A-Z0-9]*\)".*/\1/p')
  [ -n "$id" ] || { echo "$r"; return 1; }                # отказ: права, база занята
  api -N $A/v1/ops/$id/log
  r=$(api $A/v1/ops/$id); echo "$r"
  case $r in *'"state": "done"'*) ;; *) return 1 ;; esac
}
```

`"preview": true` рядом с `op` показывает план и ничего не делает.

```sh
op '{"op": "cfg.compare", "base": "shop-prod"}'                                # что изменит F7
op '{"op": "cfg.compare", "base": "shop-prod", "args": {"with": "db"}}'        # что вернет cfg.rollback
op '{"op": "cfg.dump", "base": "shop-prod"}'                                   # .cf основной конфигурации
op '{"op": "cfg.dump", "base": "shop-prod", "args": {"which": "db"}}'          # .cf базы данных
```

Доставка: файл, потом операция. Имя файла начинается с базы:

```sh
api -T shop.cf $A/v1/files/shop-test-push-1.cf
op '{"op": "cfg.compare", "base": "shop-test", "args": {"with": "shop-test-push-1.cf", "full": true}}'
op '{"op": "push", "base": "shop-test", "preview": true, "args": {"file": "shop-test-push-1.cf"}}'
op '{"op": "push", "base": "shop-test", "args": {"file": "shop-test-push-1.cf"}}'
op '{"op": "cfg.rollback", "base": "shop-test"}'                               # передумали до F7
op '{"op": "push", "base": "shop-test", "args": {"file": "shop-test-push-1.cf",
     "mode": "merge", "objects": ["Catalog.Товары"], "overwrite": true}}'      # только эти объекты
op '{"op": "push", "base": "shop-test", "args": {"file": "shop-test-push-1.cf",
     "mode": "merge", "objects": ["Role.Кладовщик"], "drop_rights": true}}'    # без прав на то, чего в базе нет
op '{"op": "cfg.load", "base": "shop-test", "args": {"file": "shop-test-push-1.cf"}}'   # без проверок push
```

Сеансы, запрет входа и копия базы:

```sh
op '{"op": "cluster.lock", "base": "shop-test",
     "args": {"message": "Обновление до 23:00", "code": "upd-7", "jobs": true}}'
op '{"op": "cluster.session.terminate", "base": "shop-test", "args": {"app": "1CV8C,WebClient"}}'
op '{"op": "cluster.session.terminate", "base": "shop-test"}'                  # все, кроме служебных
op '{"op": "base.dump", "base": "shop-test"}'                                  # .dt остается на агенте
op '{"op": "cluster.unlock", "base": "shop-test", "args": {"jobs": true}}'
```

Код и клиент, только на нерабочих базах:

```sh
op '{"op": "data.exec", "base": "shop-test", "args": {"rollback": true, "params": {"Имя": "Стол"},
     "code": "Т = Справочники.Товары.СоздатьЭлемент(); Т.Наименование = Параметры.Имя; Т.Записать(); Результат = Т.Код;"}}'
op '{"op": "data.call", "base": "shop-test", "args": {"function": "УчетТоваров.Остаток", "args": ["MUG-01"]}}'
api -T stock.epf $A/v1/files/shop-test-run-1.epf
op '{"op": "enterprise.run", "base": "shop-test", "args": {"file": "shop-test-run-1.epf", "timeout": "5m"}}'
```

Клиент работает до `timeout`, если открыл окно с вопросом. Обычно это предупреждение о внешней обработке:
у пользователя `admin` базы оно должно быть выключено, как в [admin.bsl](../data/admin.bsl).

## Операции и файлы

```sh
api "$A/v1/ops?base=shop-test"                            # операции с запуска агента
api "$A/v1/ops/op_.../log?follow=false"                   # лог, какой он сейчас, не дожидаясь конца
api -X DELETE $A/v1/ops/op_...                            # прервать; файл она не дописывает
api "$A/v1/files"                                         # выгрузки и загруженное
api -C - -O $A/v1/files/shop-test-push-1.cf               # скачать, прерванное продолжит с места обрыва
api -X DELETE $A/v1/files/shop-test-push-1.cf
```

Поле `undelivered` есть у операции, если об ее итоге не удалось сообщить кому-то из `notify`: в нем их имена.

Ошибка приходит с кодом HTTP и телом `{"error": {"code": "FORBIDDEN", "exit_code": 5, "message": "..."}}`.
