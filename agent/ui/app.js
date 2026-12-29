// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// What htmx leaves to the page: a file of a form goes into the agent's files
// first (PUT /v1/files/{name}) and the form is sent with its name, and the
// errors show.
'use strict';

const isPage = xhr => (xhr.getResponseHeader('Content-Type') || '').startsWith('text/html');

// The message of an answer of the API, or what there is of it.
function messageOf(xhr) {
  try {
    return JSON.parse(xhr.responseText).error.message;
  } catch {
    return xhr.status ? `ошибка ${xhr.status}` : 'агент не отвечает';
  }
}

// An error the server made for the page goes where the result would; one of
// the API (delete, cancel) is told in a window. A file deleted leaves its
// table: htmx swaps nothing for an answer without a body.
document.addEventListener('htmx:beforeSwap', e => {
  const {xhr, requestConfig} = e.detail;
  if (xhr.status >= 400 && isPage(xhr)) e.detail.shouldSwap = true;
  if (xhr.status === 204 && requestConfig.verb === 'delete') e.detail.shouldSwap = true;
});
document.addEventListener('htmx:responseError', e => {
  if (!isPage(e.detail.xhr) && e.detail.xhr.status !== 401) alert(messageOf(e.detail.xhr));
});
document.addEventListener('htmx:sendError', () => alert('агент не отвечает'));

const two = n => String(n).padStart(2, '0');

function stamp() {
  const t = new Date();
  return t.getFullYear() + two(t.getMonth() + 1) + two(t.getDate()) + '-' +
    two(t.getHours()) + two(t.getMinutes()) + two(t.getSeconds());
}

// <input type="file" data-field="arg.file" data-as="shop-push-{time}-{file}">:
// data-as names the file on the agent, data-field is where its name goes.
document.addEventListener('htmx:confirm', e => {
  const form = e.detail.elt;
  const input = form.querySelector && form.querySelector('input[type=file]');
  if (!input || !input.files.length) return;
  e.preventDefault();
  if (e.detail.question && !confirm(e.detail.question)) return;
  const file = input.files[0];
  const name = input.dataset.as.replace('{time}', stamp())
    .replace('{file}', () => file.name.replace(/[\/\\:*?"<>|\x00-\x1f]/g, '_').slice(-100));
  form.elements[input.dataset.field].value = name;
  const plan = form.elements.preview;
  if (plan && plan.checked) { // a plan needs the name only
    e.detail.issueRequest(true);
    return;
  }
  const button = form.querySelector('button');
  const say = (text, failed) => {
    const p = document.createElement('p');
    p.className = failed ? 'err' : 'muted';
    p.textContent = text;
    e.detail.target.replaceChildren(p);
    button.disabled = !failed;
  };
  const xhr = new XMLHttpRequest();
  xhr.open('PUT', '/v1/files/' + encodeURIComponent(name));
  const headers = JSON.parse(document.body.getAttribute('hx-headers') || '{}');
  for (const [k, v] of Object.entries(headers)) xhr.setRequestHeader(k, v);
  xhr.upload.onprogress = p => say(`${file.name} на агент: ${Math.floor(100 * p.loaded / p.total)} %`);
  xhr.onload = () => {
    if (xhr.status !== 201) return say(messageOf(xhr), true);
    say(`${file.name} загружен на агента: ${name}`);
    button.disabled = false;
    e.detail.issueRequest(true);
  };
  xhr.onerror = () => say('файл не загружен: связь с агентом прервалась', true);
  say(`${file.name} на агент`);
  xhr.send(file);
});
