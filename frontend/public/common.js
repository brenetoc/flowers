// Общие функции: запросы к API и безопасное создание элементов (только textContent — без XSS).
async function api(method, path, body, token) {
  const headers = { 'Content-Type': 'application/json' };
  if (token) headers['Authorization'] = 'Bearer ' + token;
  const res = await fetch('/api' + path, { method, headers, body: body ? JSON.stringify(body) : undefined });
  const text = await res.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch { data = { error: text }; }
  if (!res.ok) throw new Error((data && data.error) || ('HTTP ' + res.status));
  return { data, headers: res.headers };
}

function el(tag, attrs = {}, ...children) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k === 'class') e.className = v;
    else if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
    else e.setAttribute(k, v);
  }
  for (const c of children) e.append(c instanceof Node ? c : document.createTextNode(String(c ?? '')));
  return e;
}

function showMsg(target, text, ok) {
  target.replaceChildren(el('div', { class: 'msg ' + (ok ? 'ok' : 'err') }, text));
}

const STATUS_RU = { new: 'новый', assembling: 'собирается', delivering: 'в доставке', done: 'доставлен', cancelled: 'отменён' };
