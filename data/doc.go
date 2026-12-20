// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

/*
Package data reads and changes the data of a 1C:Enterprise infobase through
the COM connector – the external connection, V83.COMConnector. It is the one
place one touches data: the query, metadata, describe, exec and call
commands and the MCP server are only ways to call it, and so is the agent.

# The connector

The connector is a COM server inside the platform, comcntr.dll, and Windows
knows it only once it is registered, from a prompt run as administrator:

	regsvr32 "C:\Program Files\1cv8\8.3.27.2342\bin\comcntr.dll"

Only one version is registered at a time; the last regsvr32 wins.
platform.Connector reports which one is, and "one platform com" prints the
regsvr32 lines for every platform installed. one is a 64-bit program and
needs the 64-bit platform.

# Values

A reference comes back as {"type", "id", "text"} – "CatalogRef.Items", the
UUID (an enum value's name for an enum), the presentation – and is passed back
as a query parameter in the same shape, because "id" is what XMLString gives
and XMLValue takes. A date parameter is {"type": "Date", "id":
"2026-11-14T00:00:00"}, a list is an array.

A value storage is opened rather than shown as "ValueStorage". Arrays,
structures, maps and value tables are converted item by item, so that a
reference inside one is the same {"type", "id", "text"} as in a column; binary
data is read as JSON or text when it is that; anything else is written by 1C
itself as JSON, as XDTO XML, or in its internal format. Numbers come as
VT_DECIMAL and are converted exactly, not through a float, so a large sum keeps
its kopecks. 1C's empty date becomes null. All of this is what the MCP
extension of the prod bases returns, so the two are interchangeable.

# Running code

The external connection has no Execute and no Eval. Exec runs code through an
external data processor of our own whose only method does Выполнить(Код): it
is built with the Designer once per platform version (ExecProcessor) and
opened with the unsafe operation warning off, since one built it itself.
What the code says with Сообщить() comes back as messages, the value it puts
into Результат as the result. With rollback it runs in a transaction that is
always rolled back: the data of the base stays as it was, but what the code did
outside it – files, HTTP requests, mail – stays done.

# Threads

The connector's objects belong to the thread that created them, so one
goroutine, locked to its OS thread, holds the connection, and every call is
handed to it in turn. A call that fails because the infobase went away drops
the connection, and the next call opens a new one. A connection holds a 1C
session, and on a server a license, so it opens on the first call, closes
after IdleClose without calls, and closes on Close.
*/
package data
