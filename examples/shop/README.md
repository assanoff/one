# shop: от XML-выгрузки до выпуска

Маленькая конфигурация «Магазин», как её выгружает Конфигуратор 8.3.27: справочники Товары и
Склады, документ ПоступлениеТоваров, регистр ТоварыНаСкладах, общий модуль УчетТоваров, роли
ПолныеПрава и Кладовщик.

Настройки – две строки в `~/.config/one/config.yaml`:

```yaml
home: C:\1C\bases            # здесь будет база shop-one, проекты – в C:\1C\bases\conf
artifacts: C:\1C\artifacts   # сюда one release кладёт .cf
```

Проект и его база (из корня репозитория one):

```sh
mkdir -p C:/1C/bases/conf
cp -r examples/shop C:/1C/bases/conf/shop
cd C:/1C/bases/conf/shop
git init
git add .
git commit -m "Магазин"

one base create shop-one      # пустая база C:\1C\bases\shop-one
one deploy --update-db        # файлы → база, проверка модулей
```

Правка и выпуск:

```sh
sed -b -i 's|<v8:Length>25<|<v8:Length>50<|' Catalogs/Товары.xml   # артикул: 50 символов, было 25
one deploy -n                 # план: загрузится один объект, Catalogs/Товары
one deploy --update-db
git commit -am "Артикул до 50 символов"
one release                   # C:\1C\artifacts\shop-<дата>-<коммит>.cf
one status                    # git чист, shop-one = рабочее дерево
```

На что посмотреть:

- Первый `deploy` загружает всё, следующие – только изменённые объекты.
- `release` выгружает `.cf`, разбирает его и сверяет с коммитом. Неравный в `artifacts` не попадёт.
- `.gitattributes`: git хранит файлы 1С байт в байт. Правьте их редактором, который сохраняет
  CRLF и BOM; `sed` без `-b` заменил бы CRLF на LF.
- `.one\` – снимки, логи и состояние one. В git не попадает, как и `.env` с паролем.

База `shop-one` нужна следующему примеру, [data](../data/). Удалить её: `one base rm shop-one --yes`.
