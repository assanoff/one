<#
Сборка конфигурации в CI: коммит на входе, .cf на выходе.

  1. one base create     база сборки, только в первый раз
  2. one load            изменения коммита загружаются в базу
  3. one cfg check       проверка модулей: новая ошибка останавливает сборку
  4. one release         .cf из коммита, сверенный с git

Запускается в каталоге проекта, где лежит Configuration.xml:

  .\build.ps1 -Base C:\ci\shop-one -Out C:\ci\out

Путь к .cf выводится в stdout последней строкой.
#>
param(
    [string]$Base = 'C:\ci\shop-one',   # база сборки, отдельная от баз разработки
    [string]$Out = 'C:\ci\out'          # каталог для .cf, вне проекта или в .gitignore
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.Encoding]::UTF8   # one пишет в UTF-8

# Запускает one; код возврата не 0 становится кодом скрипта.
function Invoke-One {
    & one @args
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}

New-Item -ItemType Directory -Force $Out | Out-Null
if (-not (Test-Path "$Base\1Cv8.1CD")) { Invoke-One base create $Base | Out-Null }

# --overwrite: в базе может остаться коммит другой ветки, дорожить там нечем.
Invoke-One load -b $Base --overwrite --no-check --update-db
# Отдельной командой: проверка нужна и тогда, когда загружать было нечего.
Invoke-One cfg check -b $Base
Invoke-One release -o $Out -b $Base --no-check
