// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package platform

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"
)

// utf8BOM starts the logs of newer platforms.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// DecodeLog turns a Designer log into text: newer platforms write UTF-8 with
// a BOM, older ones Windows-1251.
func DecodeLog(b []byte) string {
	b = bytes.TrimPrefix(b, utf8BOM)
	var s string
	if utf8.Valid(b) {
		s = string(b)
	} else {
		s = decode1251(b)
	}
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// noise are the lines of a log that say nothing a reader acts on: the
// restructuring of a database lists every table it makes, thousands of
// lines in a large configuration, and a dump warns of long names in every typical configuration.
var noise = []string{
	"Новый объект:", "Новое поле:", "Новый индекс:", "Изменен ", "Изменена ", "Изменено ",
	"Удален ", "Удалена ", "Удалено ", "Реструктуризация", "Обработка структуры",
	"Сбор служебной информации", "Таблица хранилища", "Регистрация конфигурации",
	"ExtensionsInfo", "Принятие изменений", "Построение индекса",
}

// longNames is the warning of a dump about names over 80 characters,
// followed by a list of the names.
const longNames = "Конфигурация содержит объекты метаданных, длина имен которых превышает 80 символов"

// Filter drops the noise from a log and says how many lines it dropped.
func Filter(log string) (kept []string, hidden int) {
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
	for _, p := range noise {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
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

// decode1251 maps Windows-1251 to UTF-8; the platform has no other 8-bit
// encoding for its logs.
func decode1251(b []byte) string {
	var sb strings.Builder
	sb.Grow(len(b) * 2)
	for _, c := range b {
		switch {
		case c < 0x80:
			sb.WriteByte(c)
		case c >= 0xC0:
			sb.WriteRune(rune(c) - 0xC0 + 'А')
		default:
			sb.WriteRune(cp1251High[c-0x80])
		}
	}
	return sb.String()
}

// cp1251High is 0x80-0xBF of Windows-1251.
var cp1251High = [64]rune{
	'Ђ', 'Ѓ', '‚', 'ѓ', '„', '…', '†', '‡', '€', '‰', 'Љ', '‹', 'Њ', 'Ќ', 'Ћ', 'Џ',
	'ђ', '‘', '’', '“', '”', '•', '–', '—', '�', '™', 'љ', '›', 'њ', 'ќ', 'ћ', 'џ',
	' ', 'Ў', 'ў', 'Ј', '¤', 'Ґ', '¦', '§', 'Ё', '©', 'Є', '«', '¬', '­', '®', 'Ї',
	'°', '±', 'І', 'і', 'ґ', 'µ', '¶', '·', 'ё', '№', 'є', '»', 'ј', 'Ѕ', 'ѕ', 'ї',
}
