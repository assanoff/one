// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package platform

import "strings"

// steps are the runs of the platform by the names their logs have, with what a
// person sees when one begins: a run may take minutes. %s is the base. A step
// without words is one the command has told of itself, or a part of another.
// TestSteps in the root finds those that are not here.
var steps = map[string]string{
	"create": "",

	"base-dump":      "Сверка %s с файлами проекта",
	"base-dump-full": "Первая сверка %s с файлами проекта: полная выгрузка, дальше только измененного",
	"load":           "Загрузка в %s",
	"load-full":      "", // with the reason
	"check":          "Проверка модулей %s",
	"update-db":      "Обновление конфигурации базы данных %s",
	"verify-roles":   "Сверка прав ролей %s с git",
	"dump":           "Выгрузка %s в файлы проекта",
	"dump-list":      "", // what has changed, after the versions of everything
	"dump-all":       "Полная выгрузка: что-то удалено, переименовано или сменилась версия платформы",
	"dump-cf":        "Выгрузка конфигурации %s",
	"load-cf":        "Загрузка .cf в %s",
	"rollback-check": "Сравнение конфигурации базы данных %s с основной",
	"rollback":       "Возврат %s к конфигурации базы данных",
	"diff":           "Сравнение конфигурации базы данных %s с основной",
	"diff-two":       "Сравнение конфигураций",

	// A change built in a scratch base of the project.
	"merge-tree":    "Загрузка файлов проекта в служебную базу",
	"merge-stubs":   "",
	"merge-second":  "",
	"merge-from":    "Выгрузка конфигурации %s",
	"merge-to":      "",
	"merge":         "Объединение в служебной базе",
	"merge-objects": "",
	"merge-dump":    "Сверка сборки с файлами проекта",
	"merge-cf":      "",

	// Objects taken from another configuration, in a scratch base too.
	"take-source":  "Чтение источника",
	"take-root":    "",
	"take-objects": "",
	"take-base":    "Выгрузка конфигурации %s",
	"take-to":      "",
	"take-before":  "",
	"take-merge":   "Объединение в служебной базе",
	"take-dump":    "Выгрузка сборки",
	"take-cf":      "",
	"take-verify":  "",
	"take-changes": "",

	// A comparison with git says itself what it compares.
	"prod-load":     "",
	"prod-dump":     "",
	"prod-ask-load": "",
	"prod-ask-dump": "",
	"prod-ask":      "",
	"push-verify":   "",

	"dump-ib":    "Выгрузка %s в .dt",
	"restore-ib": "Загрузка .dt в %s",
	"ib-check":   "Проверка %s",
	"ib-repair":  "Исправление %s",

	"ext-target": "Чтение конфигурации %s",
	"ext-load":   "Загрузка расширения в %s",
	"ext-apply":  "Обновление базы данных %s",
	"ext-export": "Выгрузка расширений %s",
	"ext-rm":     "Удаление расширения из %s",

	"build-epf":  "Сборка обработки",
	"export-epf": "Выгрузка обработки в файлы",
	"run":        "Запуск клиента 1С в %s",

	// The operations of an agent.
	"cfg-dump":        "Выгрузка конфигурации %s",
	"cfg-load":        "Загрузка .cf в %s",
	"cfg-compare":     "Сравнение конфигураций %s",
	"enterprise-run":  "Запуск клиента 1С в %s",
	"push-check":      "Есть ли в %s непринятые правки: сравнение конфигурации базы данных с основной",
	"push-before":     "Выгрузка основной конфигурации %s до доставки",
	"push-load":       "Загрузка .cf в %s",
	"push-merge":      "Объединение в %s",
	"push-pending":    "Что изменит F7 в %s: сравнение конфигурации базы данных с основной",
	"push-after":      "Выгрузка основной конфигурации %s после доставки, для сверки с git",
	"rollback-before": "Выгрузка основной конфигурации %s до возврата",
}

// stepWords are the words of a step on a base.
func stepWords(step, base string) string {
	return strings.ReplaceAll(steps[step], "%s", base)
}
