<#
Обновление рабочей базы через one agent: от коммита до открытого входа.

  1. one release                 .cf из HEAD, сверенный с git
  2. one push                    .cf → основная конфигурация; пользователи работают
  3. one cluster lock            вход закрыт, открыть его можно кодом
  4. one cluster session kill    сеансы завершены
  5. one base dump --keep        копия .dt остаётся на сервере
  6. человек: Конфигуратор, F7   только он меняет базу данных
  7. one cfg compare             F7 принял всё, что доставлено
  8. one cluster unlock          вход открыт

Что бы ни случилось после шага 3 – отказ, Ctrl+C – вход открывается обратно.
Запускать в каталоге проекта:

  .\deliver.ps1
  .\deliver.ps1 -Base shop-test -Message "Обновление до 23:00"
  .\deliver.ps1 -Merge Catalog.Товары,CommonModule.УчетТоваров
#>
param(
    [string]$Base = 'shop-prod',
    [string]$Message = 'Обновление, вход откроется через несколько минут',
    [string]$Code = 'upd-' + (Get-Random -Minimum 100000 -Maximum 999999),
    [string[]]$Merge = @()     # только эти объекты; без него – .cf целиком
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.Encoding]::UTF8   # one пишет в UTF-8

# Запускает one и останавливает скрипт, если код возврата не 0.
function Invoke-One {
    & one @args
    if ($LASTEXITCODE -ne 0) { throw "one $($args[0..1] -join ' '): код $LASTEXITCODE" }
}

function Get-Pending { Invoke-One cfg compare -b $Base --json -q | ConvertFrom-Json }

function Write-Step($text) { Write-Host "`n== $text" -ForegroundColor Cyan }

Write-Step 'Выпуск .cf из HEAD'
$cf = Invoke-One release

Write-Step "Доставка в основную конфигурацию $Base"
$objects = $Merge | ForEach-Object { '--merge', $_ }
Invoke-One push $Base --allow-prod @objects
if ((Get-Pending).same) { Write-Host 'Принимать нечего: база уже равна выпуску.'; exit 0 }

$jobs = @()
try {
    Write-Step 'Закрываю вход'
    $lock = 'cluster', 'lock', '-b', $Base, '--allow-prod', '--message', $Message, '--code', $Code
    $was = Invoke-One @lock --json | ConvertFrom-Json
    # Регламентные задания, выключенные до нас (копия базы), так и остаются.
    if (-not $was.scheduled_jobs_deny) {
        $jobs = @('--jobs')
        Invoke-One @lock --jobs
    }

    Write-Step 'Сеансы'
    Invoke-One cluster session kill -b $Base --allow-prod --message $Message --yes

    Write-Step 'Копия базы: остаётся на сервере'
    Invoke-One base dump -b $Base --keep

    Write-Step 'Очередь за вами'
    Write-Host "Откройте Конфигуратор базы $Base с параметром /UC$Code, нажмите F7 и закройте его."
    while ($true) {
        $answer = Read-Host 'Enter – проверить, q – открыть вход, не дожидаясь F7'
        if ($null -eq $answer -or $answer -eq 'q') { throw "$Base не обновлена. Доставленное осталось в основной конфигурации; убрать его: one cfg rollback -b $Base --allow-prod" }
        $pending = Get-Pending
        if ($pending.same) { break }
        Write-Host "Ещё не принято:`n$($pending.report)" -ForegroundColor Yellow
    }
}
finally {
    Write-Step 'Открываю вход'
    foreach ($try in 1..24) {   # прерванная операция ещё может идти, тогда агент откажет
        & one cluster unlock -b $Base --allow-prod @jobs
        if ($LASTEXITCODE -eq 0) { break }
        Start-Sleep 5
    }
    if ($LASTEXITCODE -ne 0) { Write-Warning "Вход в $Base не открылся: one cluster unlock -b $Base --allow-prod $jobs" }
}
Write-Host "`n$Base обновлена: $(Split-Path $cf -Leaf)" -ForegroundColor Green
