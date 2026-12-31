// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package platform

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	utf16 "golang.org/x/text/encoding/unicode"
)

// utf8BOM starts the logs of newer platforms.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// utf16BOM starts the reports of /CompareCfg.
var utf16BOM = []byte{0xFF, 0xFE}

// DecodeLog turns a Designer log or report into text: newer platforms write
// logs in UTF-8 with a BOM, older ones in Windows-1251, and reports are
// UTF-16.
func DecodeLog(b []byte) string {
	if bytes.HasPrefix(b, utf16BOM) {
		b, _ = utf16.UTF16(utf16.LittleEndian, utf16.ExpectBOM).NewDecoder().Bytes(b)
	}
	b = bytes.TrimPrefix(b, utf8BOM)
	if !utf8.Valid(b) { // the platform has no other 8-bit encoding for its logs
		b, _ = charmap.Windows1251.NewDecoder().Bytes(b)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// noise are the lines of a log that say nothing a reader acts on: the
// restructuring of a database lists every table it makes, thousands of
// lines in a large configuration, and a dump warns of long names in every typical configuration.
var noise = []string{
	"Новый объект:", "Новое поле:", "Новый индекс:", "Изменен ", "Изменена ", "Изменено ",
	"Удален ", "Удалена ", "Удалено ", "Реструктуризация", "Обработка структуры",
	"Сбор служебной информации", "Таблица хранилища", "Регистрация конфигурации",
	"ExtensionsInfo", "Принятие изменений", "Построение индекса", "Объект изменен: ",
	"Расширение конфигурации было успешно удалено",
	"Загрузка внешней обработки", "Выгрузка внешней обработки", "Корневой файл выгрузки", "Целевой каталог",
	"Загрузка завершена", "Выгрузка завершена", "Входной бинарный файл", "Каталог или корневой файл", "Формат: ",
}

// success ends the only line of a run with nothing to tell.
var success = regexp.MustCompile(`успешно завершен[ао]$`)

// longNames is the warning of a dump about names over 80 characters,
// followed by a list of the names.
const longNames = "Конфигурация содержит объекты метаданных, длина имен которых превышает 80 символов"

// filter drops the noise from a log and says how many lines it dropped.
func filter(log string) (kept []string, hidden int) {
	inNames := false
	for line := range strings.SplitSeq(strings.TrimRight(log, "\n"), "\n") {
		t := strings.TrimSpace(line)
		switch {
		case t == "":
			continue
		case strings.HasPrefix(t, longNames):
			inNames = true
			hidden++
			continue
		case inNames && (isIdent(t) || strings.HasPrefix(t, "Возможны проблемы") ||
			strings.HasPrefix(t, "Рекомендуется заменить")):
			hidden++
			continue
		case strings.HasSuffix(t, "Имя не уникально!"):
			hidden++
			continue
		}
		inNames = false
		if isNoise(t) {
			hidden++
			continue
		}
		kept = append(kept, line)
	}
	return kept, hidden
}

func isNoise(t string) bool {
	return success.MatchString(t) || slices.ContainsFunc(noise, func(p string) bool {
		return strings.HasPrefix(t, p)
	})
}

// isIdent is a line that is one 1C name: letters, digits and _.
func isIdent(t string) bool {
	for _, r := range t {
		if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}
