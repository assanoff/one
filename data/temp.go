// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package data

import (
	"context"
	"encoding/base64"
	"fmt"
)

// PutTemp puts data into the temporary storage of the connection's session
// and returns its address, which functions of the base take for a file
// (ПолучитьИзВременногоХранилища). The address lives as long as the
// connection.
func (c *Conn) PutTemp(ctx context.Context, data []byte) (string, error) {
	var addr string
	err := c.do(ctx, func(s *session) error {
		var own owned
		defer own.release()
		bin, err := callObj(s.conn, "Base64Значение", base64.StdEncoding.EncodeToString(data))
		if err != nil {
			return fmt.Errorf("файл в базу: %w", err)
		}
		own.add(bin)
		addr, err = callStr(s.conn, "ПоместитьВоВременноеХранилище", bin)
		return err
	})
	return addr, err
}

// GetTemp reads the binary data at an address of the temporary storage, as
// functions of the base return a file.
func (c *Conn) GetTemp(ctx context.Context, addr string) ([]byte, error) {
	var data []byte
	err := c.do(ctx, func(s *session) error {
		var own owned
		defer own.release()
		bin, err := callObj(s.conn, "ПолучитьИзВременногоХранилища", addr)
		if err != nil {
			return fmt.Errorf("файл из базы: %w", err)
		}
		own.add(bin)
		text, err := callStr(s.conn, "Base64Строка", bin)
		if err != nil {
			return fmt.Errorf("файл из базы: %w", err)
		}
		// Base64Строка breaks lines; the decoder skips \r and \n.
		data, err = base64.StdEncoding.DecodeString(text)
		return err
	})
	return data, err
}
