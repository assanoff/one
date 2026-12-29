// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package platform

import (
	"slices"
	"strings"
)

// kindNames are the kinds of objects a configuration is made of: as its XML
// dump and the settings of a merge name them, and as the reports and the logs
// of the Designer do.
var kindNames = []struct{ name, ru string }{
	{"AccountingRegister", "РегистрБухгалтерии"},
	{"AccumulationRegister", "РегистрНакопления"},
	{"Bot", "Бот"},
	{"BusinessProcess", "БизнесПроцесс"},
	{"CalculationRegister", "РегистрРасчета"},
	{"Catalog", "Справочник"},
	{"ChartOfAccounts", "ПланСчетов"},
	{"ChartOfCalculationTypes", "ПланВидовРасчета"},
	{"ChartOfCharacteristicTypes", "ПланВидовХарактеристик"},
	{"CommandGroup", "ГруппаКоманд"},
	{"CommonAttribute", "ОбщийРеквизит"},
	{"CommonCommand", "ОбщаяКоманда"},
	{"CommonForm", "ОбщаяФорма"},
	{"CommonModule", "ОбщийМодуль"},
	{"CommonPicture", "ОбщаяКартинка"},
	{"CommonTemplate", "ОбщийМакет"},
	{"Constant", "Константа"},
	{"DataProcessor", "Обработка"},
	{"DefinedType", "ОпределяемыйТип"},
	{"Document", "Документ"},
	{"DocumentJournal", "ЖурналДокументов"},
	{"DocumentNumerator", "НумераторДокументов"},
	{"Enum", "Перечисление"},
	{"EventSubscription", "ПодпискаНаСобытие"},
	{"ExchangePlan", "ПланОбмена"},
	{"ExternalDataSource", "ВнешнийИсточникДанных"},
	{"FilterCriterion", "КритерийОтбора"},
	{"FunctionalOption", "ФункциональнаяОпция"},
	{"FunctionalOptionsParameter", "ПараметрФункциональныхОпций"},
	{"HTTPService", "HTTPСервис"},
	{"InformationRegister", "РегистрСведений"},
	{"IntegrationService", "СервисИнтеграции"},
	{"Language", "Язык"},
	{"Report", "Отчет"},
	{"Role", "Роль"},
	{"ScheduledJob", "РегламентноеЗадание"},
	{"Sequence", "Последовательность"},
	{"SessionParameter", "ПараметрСеанса"},
	{"SettingsStorage", "ХранилищеНастроек"},
	{"Style", "Стиль"},
	{"StyleItem", "ЭлементСтиля"},
	{"Subsystem", "Подсистема"},
	{"Task", "Задача"},
	{"WebService", "WebСервис"},
	{"WebSocketClient", "WebSocketКлиент"},
	{"WSReference", "WSСсылка"},
	{"XDTOPackage", "ПакетXDTO"},
}

// ObjectNames are the objects of list, as people write them, by the names of
// ObjectName, each once.
func ObjectNames(list []string) []string {
	var names []string
	for _, n := range list {
		if n = ObjectName(strings.TrimSpace(n)); n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names
}

// ObjectName is the full name of an object with its kind as a dump has it,
// the one form one prints and takes: Справочник.Товары and catalog.Товары
// are Catalog.Товары. A kind it does not know stays as it is.
func ObjectName(full string) string {
	kind, rest, ok := strings.Cut(full, ".")
	if !ok {
		return full
	}
	// The letter yo, \u0451: the platform's own names have \u0435 instead.
	plain := strings.NewReplacer("\u0451", "е", "\u0401", "Е").Replace(kind)
	for _, k := range kindNames {
		if strings.EqualFold(plain, k.name) || strings.EqualFold(plain, k.ru) {
			return k.name + "." + rest
		}
	}
	return full
}
