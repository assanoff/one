// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package data

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/platform"
)

// The exec processor: an external data processor whose one method runs the
// code it is given. Its local variable Результат is what the code returns,
// its parameter Параметры the Structure of the values the code is given.
const (
	execName   = "one_exec"
	execMethod = "one_Выполнить"
)

// execXML describes the processor in the Designer's XML format. Version 2.10
// is 8.3.10's: a newer Designer reads it, and the processor has nothing a
// newer format would add. The UUIDs are fixed, so every build is the same
// processor.
const execXML = `<?xml version="1.0" encoding="UTF-8"?>
<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses" xmlns:v8="http://v8.1c.ru/8.1/data/core" ` +
	`xmlns:xr="http://v8.1c.ru/8.3/xcf/readable" xmlns:xs="http://www.w3.org/2001/XMLSchema" ` +
	`xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" version="2.10">
	<ExternalDataProcessor uuid="6f1f8a0e-6c43-4d5e-9b52-0a7c2e5f3d01">
		<InternalInfo>
			<xr:ContainedObject>
				<xr:ClassId>c3831ec8-d8d5-4f93-8a22-f9bfae07327f</xr:ClassId>
				<xr:ObjectId>6f1f8a0e-6c43-4d5e-9b52-0a7c2e5f3d02</xr:ObjectId>
			</xr:ContainedObject>
			<xr:GeneratedType name="ExternalDataProcessorObject.one_exec" category="Object">
				<xr:TypeId>6f1f8a0e-6c43-4d5e-9b52-0a7c2e5f3d03</xr:TypeId>
				<xr:ValueId>6f1f8a0e-6c43-4d5e-9b52-0a7c2e5f3d04</xr:ValueId>
			</xr:GeneratedType>
		</InternalInfo>
		<Properties>
			<Name>one_exec</Name>
			<Synonym/>
			<Comment/>
			<DefaultForm/>
			<AuxiliaryForm/>
		</Properties>
		<ChildObjects/>
	</ExternalDataProcessor>
</MetaDataObject>
`

// execModule is the processor's object module, with the CRLF and BOM the
// Designer writes.
const execModule = bom + "Функция one_Выполнить(one_Код, Параметры) Экспорт\r\n" +
	"\tРезультат = Неопределено;\r\n" +
	"\tВыполнить(one_Код);\r\n" +
	"\tВозврат Результат;\r\n" +
	"КонецФункции\r\n"

// ExecProcessor returns the processor Exec runs code with, building it the
// first time with the Designer r runs. It must be the platform of the
// registered connector: an .epf opens only in the platform that built it or
// a newer one. dir keeps the processor, named after a hash of its source so
// that a change of the source builds a new one, and the scratch base the
// Designer builds it in.
func ExecProcessor(ctx context.Context, r *platform.Runner, dir string) (string, error) {
	sum := sha256.Sum256([]byte(execXML + execModule))
	epf := filepath.Join(dir, fmt.Sprintf("%s-%x.epf", execName, sum[:4]))
	if fileflow.Exists(epf) {
		return epf, nil
	}
	conn, unlock, err := platform.Scratch(ctx, r, dir)
	if err != nil {
		return "", err
	}
	defer unlock()
	// Another run may have built it while this one waited for the base.
	if fileflow.Exists(epf) {
		return epf, nil
	}
	if r.Preview {
		return epf, r.BuildExternal(ctx, conn, filepath.Join(dir, "src", execName+".xml"), epf)
	}
	src, err := os.MkdirTemp(dir, "src-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(src) //nolint:errcheck // a temporary folder
	root := filepath.Join(src, execName+".xml")
	module := filepath.Join(src, execName, "Ext", "ObjectModule.bsl")
	if err := os.MkdirAll(filepath.Dir(module), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(root, []byte(execXML), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(module, []byte(execModule), 0o644); err != nil {
		return "", err
	}
	built := filepath.Join(src, execName+".epf")
	if err := r.BuildExternal(ctx, conn, root, built); err != nil {
		return "", err
	}
	data, err := os.ReadFile(built)
	if err != nil {
		return "", fmt.Errorf("обработка не собрана: %w", err)
	}
	return epf, fileflow.ReplaceBytes(epf, data, 0o644)
}
