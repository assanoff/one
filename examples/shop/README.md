# shop: от XML-выгрузки до выпуска

Маленькая конфигурация Магазин, как ее выгружает Конфигуратор 8.3.27: справочники Товары и
Склады, документ ПоступлениеТоваров, регистр ТоварыНаСкладах, общий модуль УчетТоваров, роли
ПолныеПрава и Кладовщик.

Настройки не нужны: все ложится в каталог `~/one`, в Windows это `C:\Users\<имя>\one`. Другой каталог
задает ключ `home`: [settings.md](../../docs/settings.md).

Проект и его база (из корня репозитория one):

```sh
mkdir -p ~/one/conf
cp -r examples/shop ~/one/conf/shop
cd ~/one/conf/shop
git init
git add .
git commit -m "Магазин"

one base create shop-one      # пустая база ~/one/shop-one
one deploy --update-db        # из файлов в базу, проверка модулей
```

Правка и выпуск:

```sh
sed -b -i 's|<v8:Length>25<|<v8:Length>50<|' Catalogs/Товары.xml   # артикул: 50 символов, было 25
one deploy -n                 # план: загрузится один объект, Catalogs/Товары
one deploy --update-db
git commit -am "Артикул до 50 символов"
one release                   # ~/one/artifacts/shop-<дата>-<коммит>.cf
one status                    # git чист, shop-one = рабочее дерево
```

На что посмотреть:

- Первый `deploy` загружает все, следующие только измененные объекты.
- `release` выгружает `.cf`, разбирает его и сверяет с коммитом. Неравный в `artifacts` не попадет.
- `.gitattributes`: git хранит файлы 1С байт в байт. Правьте их редактором, который сохраняет
  CRLF и BOM; `sed` без `-b` заменил бы CRLF на LF. В модулях `deploy` вернет CRLF сам, в XML нет.
- В `.one\` лежат снимки, логи и состояние one. В git не попадает, как и `.env` с паролем.

База `shop-one` нужна следующему примеру, [data](../data/). Удалить ее: `one base rm shop-one --yes`.
