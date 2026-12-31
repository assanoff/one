// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package data

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	ole "github.com/go-ole/go-ole"

	"github.com/assanoff/one/com"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/trace"
)

// kinds are the collections of Metadata that Metadata lists: the platform's
// name, the Russian one, and the singular of both, as a full name starts
// (Catalog.Items, Справочник.Номенклатура).
var kinds = []struct{ name, ru, one, oneRu string }{
	{"AccountingRegisters", "РегистрыБухгалтерии", "AccountingRegister", "РегистрБухгалтерии"},
	{"AccumulationRegisters", "РегистрыНакопления", "AccumulationRegister", "РегистрНакопления"},
	{"BusinessProcesses", "БизнесПроцессы", "BusinessProcess", "БизнесПроцесс"},
	{"CalculationRegisters", "РегистрыРасчета", "CalculationRegister", "РегистрРасчета"},
	{"Catalogs", "Справочники", "Catalog", "Справочник"},
	{"ChartsOfAccounts", "ПланыСчетов", "ChartOfAccounts", "ПланСчетов"},
	{"ChartsOfCalculationTypes", "ПланыВидовРасчета", "ChartOfCalculationTypes", "ПланВидовРасчета"},
	{"ChartsOfCharacteristicTypes", "ПланыВидовХарактеристик", "ChartOfCharacteristicTypes", "ПланВидовХарактеристик"},
	{"CommonModules", "ОбщиеМодули", "CommonModule", "ОбщийМодуль"},
	{"Constants", "Константы", "Constant", "Константа"},
	{"DataProcessors", "Обработки", "DataProcessor", "Обработка"},
	{"DocumentJournals", "ЖурналыДокументов", "DocumentJournal", "ЖурналДокументов"},
	{"Documents", "Документы", "Document", "Документ"},
	{"Enums", "Перечисления", "Enum", "Перечисление"},
	{"EventSubscriptions", "ПодпискиНаСобытия", "EventSubscription", "ПодпискаНаСобытие"},
	{"ExchangePlans", "ПланыОбмена", "ExchangePlan", "ПланОбмена"},
	{"HTTPServices", "HTTPСервисы", "HTTPService", "HTTPСервис"},
	{"InformationRegisters", "РегистрыСведений", "InformationRegister", "РегистрСведений"},
	{"Reports", "Отчеты", "Report", "Отчет"},
	{"Roles", "Роли", "Role", "Роль"},
	{"ScheduledJobs", "РегламентныеЗадания", "ScheduledJob", "РегламентноеЗадание"},
	{"Tasks", "Задачи", "Task", "Задача"},
	{"WebServices", "WebСервисы", "WebService", "WebСервис"},
}

// Kind is the platform's name of a kind of metadata given in either
// language, plural or singular: "Справочники", "catalog" give "Catalogs".
// The platform's Russian names have no \u0451, the letter yo: a name typed
// with it is the one with \u0435.
func Kind(name string) (string, error) {
	plain := strings.NewReplacer("\u0451", "е", "\u0401", "Е").Replace(name)
	for _, k := range kinds {
		for _, n := range []string{k.name, k.ru, k.one, k.oneRu} {
			if strings.EqualFold(n, plain) {
				return k.name, nil
			}
		}
	}
	return "", config.NotFound("вид %q не известен: %s", name, strings.Join(Kinds(), ", "))
}

// Folder is the folder of a configuration dump that holds the objects of
// kind, named as Kind takes it or as a full name starts (Catalog,
// FilterCriterion): the platform's name of the kinds Metadata lists, the
// singular with an s for the rest, FilterCriteria for FilterCriterion.
func Folder(kind string) string {
	if k, err := Kind(kind); err == nil {
		return k
	}
	if strings.EqualFold(kind, "FilterCriterion") {
		return "FilterCriteria"
	}
	return kind + "s"
}

// KindsRu are the kinds of metadata Metadata lists, by their Russian names.
func KindsRu() []string {
	names := make([]string, len(kinds))
	for i, k := range kinds {
		names[i] = k.ru
	}
	slices.Sort(names)
	return names
}

// Kinds are the kinds of metadata Metadata lists, by the platform's names.
func Kinds() []string {
	names := make([]string, len(kinds))
	for i, k := range kinds {
		names[i] = k.name
	}
	return names
}

// FullNames are the full names an object called name may have, one of every
// kind Metadata lists.
func FullNames(name string) []string {
	names := make([]string, len(kinds))
	for i, k := range kinds {
		names[i] = k.oneRu + "." + name
	}
	return names
}

// MetaItem is one metadata object in a list.
type MetaItem struct {
	Name     string `json:"name"`
	FullName string `json:"full_name"`
	Synonym  string `json:"synonym,omitempty"`
}

// Metadata lists the objects of one kind, sorted by name; with contains,
// only those whose name or synonym holds it, in any case.
func (c *Conn) Metadata(ctx context.Context, kind, contains string) ([]MetaItem, error) {
	k, err := Kind(kind)
	if err != nil {
		return nil, err
	}
	var out []MetaItem
	err = c.do(ctx, call{"метаданные", []any{"вид", k, "содержит", contains}}, func(s *session) (err error) {
		out, err = s.metadataList(k, contains)
		return err
	})
	return out, err
}

func (s *session) metadataList(kind, contains string) ([]MetaItem, error) {
	md, err := getObj(s.conn, "Metadata")
	if err != nil {
		return nil, err
	}
	defer md.Release()
	coll, err := getObj(md, kind)
	if err != nil {
		return nil, err
	}
	defer coll.Release()
	items := []MetaItem{}
	needle := strings.ToLower(contains)
	err = eachObject(coll, func(obj *ole.IDispatch) error {
		item, err := metaItem(obj)
		if err != nil {
			return err
		}
		hay := strings.ToLower(item.Name + " " + item.Synonym)
		if needle == "" || strings.Contains(hay, needle) {
			items = append(items, item)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(items, func(a, b MetaItem) int {
		return strings.Compare(a.Name, b.Name)
	})
	return items, nil
}

func metaItem(obj *ole.IDispatch) (MetaItem, error) {
	var it MetaItem
	var err error
	if it.Name, err = getStr(obj, "Name"); err != nil {
		return it, err
	}
	if it.FullName, err = callStr(obj, "FullName"); err != nil {
		return it, err
	}
	it.Synonym, err = getStr(obj, "Synonym")
	return it, err
}

// Field is an attribute, dimension or resource of a metadata object. Type is
// written as a query would name it: Строка(150), Число(15,2),
// Справочник.Номенклатура; a composite type joins its types with commas.
type Field struct {
	Name    string `json:"name"`
	Synonym string `json:"synonym,omitempty"`
	Type    string `json:"type"`
}

// Table is a tabular section.
type Table struct {
	Name       string  `json:"name"`
	Synonym    string  `json:"synonym,omitempty"`
	Attributes []Field `json:"attributes,omitempty"`
}

// EnumValue is a value of an enum.
type EnumValue struct {
	Name    string `json:"name"`
	Synonym string `json:"synonym,omitempty"`
}

// MetaObject describes one metadata object.
type MetaObject struct {
	FullName        string      `json:"full_name"`
	Synonym         string      `json:"synonym,omitempty"`
	Dimensions      []Field     `json:"dimensions,omitempty"`
	Resources       []Field     `json:"resources,omitempty"`
	Attributes      []Field     `json:"attributes,omitempty"`
	TabularSections []Table     `json:"tabular_sections,omitempty"`
	Values          []EnumValue `json:"values,omitempty"`
}

// Describe describes one metadata object by its full name, in either
// language: its attributes, dimensions, resources, tabular sections and, for
// an enum, its values.
func (c *Conn) Describe(ctx context.Context, fullName string) (*MetaObject, error) {
	var out *MetaObject
	err := c.do(ctx, call{"описание", []any{"объект", fullName}}, func(s *session) (err error) {
		out, err = s.describe(fullName)
		return err
	})
	return out, err
}

func (s *session) describe(fullName string) (*MetaObject, error) {
	obj, err := s.findMetadata(fullName)
	if err != nil {
		return nil, err
	}
	defer obj.Release()

	item, err := metaItem(obj)
	if err != nil {
		return nil, err
	}
	out := &MetaObject{FullName: item.FullName, Synonym: item.Synonym}
	if out.Dimensions, err = s.fields(obj, "Dimensions"); err != nil {
		return nil, err
	}
	if out.Resources, err = s.fields(obj, "Resources"); err != nil {
		return nil, err
	}
	if out.Attributes, err = s.fields(obj, "Attributes"); err != nil {
		return nil, err
	}
	err = eachChild(obj, "TabularSections", func(ts *ole.IDispatch) error {
		t, err := s.tabularSection(ts)
		out.TabularSections = append(out.TabularSections, t)
		return err
	})
	if err != nil {
		return nil, err
	}
	err = eachChild(obj, "EnumValues", func(v *ole.IDispatch) error {
		it, err := metaItem(v)
		out.Values = append(out.Values, EnumValue{Name: it.Name, Synonym: it.Synonym})
		return err
	})
	return out, err
}

func (s *session) findMetadata(fullName string) (*ole.IDispatch, error) {
	md, err := getObj(s.conn, "Metadata")
	if err != nil {
		return nil, err
	}
	defer md.Release()
	obj, err := optObj(md, "FindByFullName", fullName)
	if err == nil && obj == nil {
		err = config.NotFound("нет объекта метаданных %s", fullName)
	}
	return obj, err
}

func (s *session) tabularSection(ts *ole.IDispatch) (Table, error) {
	item, err := metaItem(ts)
	if err != nil {
		return Table{}, err
	}
	attrs, err := s.fields(ts, "Attributes")
	return Table{Name: item.Name, Synonym: item.Synonym, Attributes: attrs}, err
}

// eachChild calls f for every object of a collection of obj. A collection
// this kind of object does not have (a catalog's dimensions) is no error,
// just empty.
func eachChild(obj *ole.IDispatch, coll string, f func(*ole.IDispatch) error) error {
	c, err := getObj(obj, coll)
	if err != nil {
		return nil // the kind has no such collection
	}
	defer c.Release()
	return eachObject(c, f)
}

func (s *session) fields(obj *ole.IDispatch, coll string) ([]Field, error) {
	var out []Field
	err := eachChild(obj, coll, func(a *ole.IDispatch) error {
		f, err := s.fieldInfo(a)
		out = append(out, f)
		return err
	})
	return out, err
}

func (s *session) fieldInfo(a *ole.IDispatch) (Field, error) {
	item, err := metaItem(a)
	if err != nil {
		return Field{}, err
	}
	td, err := getObj(a, "Type")
	if err != nil {
		return Field{}, err
	}
	defer td.Release()
	typ, err := s.typeName(td)
	return Field{Name: item.Name, Synonym: item.Synonym, Type: typ}, err
}

// typeName writes a type description the way a query names its types. The
// presentation 1C gives ("Номенклатура") does not say which table to look
// in, so references are named by their metadata object instead.
func (s *session) typeName(td *ole.IDispatch) (string, error) {
	types, err := callObj(td, "Types")
	if err != nil {
		return "", err
	}
	defer types.Release()
	var parts []string
	err = eachObject(types, func(t *ole.IDispatch) error {
		p, err := s.oneType(td, t)
		parts = append(parts, p)
		return err
	})
	if err != nil {
		return "", err
	}
	return strings.Join(parts, ", "), nil
}

func (s *session) oneType(td, t *ole.IDispatch) (string, error) {
	switch name, _ := xmlName(s.conn, "XMLType", t); name {
	case "string":
		n, err := qualifier(td, "StringQualifiers", "Length")
		if err != nil || n == 0 {
			return "Строка", err
		}
		return fmt.Sprintf("Строка(%d)", n), nil
	case "decimal":
		digits, err := qualifier(td, "NumberQualifiers", "Digits")
		if err != nil {
			return "", err
		}
		frac, err := qualifier(td, "NumberQualifiers", "FractionDigits")
		return fmt.Sprintf("Число(%d,%d)", digits, frac), err
	case "dateTime":
		q, err := getObj(td, "DateQualifiers")
		if err != nil {
			return "", err
		}
		defer q.Release()
		parts, err := getObj(q, "DateFractions")
		if err != nil {
			return "", err
		}
		defer parts.Release()
		return callStr(s.conn, "String", parts)
	}
	md, err := getObj(s.conn, "Metadata")
	if err != nil {
		return "", err
	}
	defer md.Release()
	obj, err := optObj(md, "FindByType", t)
	if err != nil {
		return "", err
	}
	if obj != nil {
		defer obj.Release()
		return callStr(obj, "FullName")
	}
	return callStr(s.conn, "String", t)
}

// xmlName asks from.method(arg), XMLType of a type or XMLTypeOf of a value,
// for the XML name of its type ("string", "decimal", "CatalogRef.Items"),
// or "" for a type without one.
func xmlName(from *ole.IDispatch, method string, arg *ole.IDispatch) (string, error) {
	t, err := optObj(from, method, arg)
	if err != nil || t == nil {
		return "", err
	}
	defer t.Release()
	return getStr(t, "TypeName")
}

func qualifier(td *ole.IDispatch, group, name string) (int, error) {
	q, err := getObj(td, group)
	if err != nil {
		return 0, err
	}
	defer q.Release()
	return getInt(q, name)
}

// Info describes the base on the other end.
type Info struct {
	Infobase      string `json:"infobase"`
	User          string `json:"user"`
	Configuration string `json:"configuration"`
	Synonym       string `json:"synonym,omitempty"`
	Version       string `json:"version,omitempty"`
	Compatibility string `json:"compatibility_mode,omitempty"`
	Platform      string `json:"platform,omitempty"`
	Write         bool   `json:"write"`
}

// Info tells which base this is: its connection string, the configuration,
// its version and compatibility mode, the platform and the 1C user.
func (c *Conn) Info(ctx context.Context) (*Info, error) {
	var out *Info
	err := c.do(ctx, call{what: "сведения о базе"}, func(s *session) (err error) {
		out, err = s.info()
		return err
	})
	return out, err
}

func (s *session) info() (*Info, error) {
	md, err := getObj(s.conn, "Metadata")
	if err != nil {
		return nil, err
	}
	defer md.Release()
	var out Info
	var errs []error
	str := func(dst *string, d *ole.IDispatch, name string) {
		var err error
		*dst, err = getStr(d, name)
		errs = append(errs, err)
	}
	str(&out.Configuration, md, "Name")
	str(&out.Synonym, md, "Synonym")
	str(&out.Version, md, "Version")
	if mode, err := com.Get(md, "CompatibilityMode"); err == nil {
		if mode.VT == ole.VT_DISPATCH {
			out.Compatibility, err = callStr(s.conn, "String", mode.ToIDispatch())
			errs = append(errs, err)
		}
		mode.Clear() //nolint:errcheck // releasing a reference
	}
	if si, err := s.newObject("SystemInfo"); err == nil {
		str(&out.Platform, si, "AppVersion")
		si.Release()
	}
	cs, err := callStr(s.conn, "InfoBaseConnectionString")
	out.Infobase = trace.Hide(cs) // 1C leaves the password out; in case it does not
	errs = append(errs, err)
	out.User, err = callStr(s.conn, "UserName")
	errs = append(errs, err)
	return &out, errors.Join(errs...)
}
