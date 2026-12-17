// Администрирование: пользователи, роли, права (RBAC, этап 7).
const $ = (id) => document.getElementById(id);
let token = sessionStorage.getItem('shopToken');
let me = null, roles = [];
const can = (p) => (me?.permissions || []).includes(p);

$('loginForm').onsubmit = async (ev) => {
  ev.preventDefault();
  try {
    const { data } = await api('POST', '/auth/login', { username: $('username').value.trim(), password: $('password').value });
    token = data.token; sessionStorage.setItem('shopToken', token); $('password').value = '';
    await enter();
  } catch (e) { showMsg($('loginMsg'), 'Ошибка входа: ' + e.message, false); }
};
$('logoutBtn').onclick = async () => {
  try { await api('POST', '/auth/logout', null, token); } catch { /* уже вышли */ }
  sessionStorage.removeItem('shopToken'); location.reload();
};

async function enter() {
  me = (await api('GET', '/auth/me', null, token)).data;
  $('whoami').textContent = `${me.username} (${me.role})`;
  if (!can('users:manage') && !can('staff:manage')) {
    showMsg($('loginMsg'), 'У вашей роли нет прав на управление пользователями', false); return;
  }
  $('loginSection').classList.add('hidden');
  $('panel').classList.remove('hidden');
  $('roleCreate').classList.toggle('hidden', !can('users:manage'));
  if (!can('users:manage')) $('shopField').classList.add('hidden');
  await Promise.all([loadRoles(), loadUsers()]);
}

async function loadRoles() {
  roles = (await api('GET', '/admin/roles', null, token)).data;
  $('roles').replaceChildren(...roles.map((r) => el('tr', {},
    el('td', {}, el('strong', {}, r.name), r.is_builtin ? el('div', { class: 'muted' }, 'встроенная') : ''),
    el('td', {}, r.description),
    el('td', {}, ...r.permissions.map((p) => el('span', { class: 'badge' }, p)).flatMap((b) => [b, ' '])))));
  const allowed = can('users:manage') ? roles : roles.filter((r) => r.name === 'florist');
  $('roleSelect').replaceChildren(...allowed.map((r) => el('option', { value: r.name }, r.name)));
  if (can('users:manage')) {
    const perms = (await api('GET', '/admin/permissions', null, token)).data.filter((p) => p.code !== 'users:manage');
    $('permBoxes').replaceChildren(...perms.map((p) => el('label', { style: 'flex:0 0 32%' },
      el('input', { type: 'checkbox', name: 'perm', value: p.code, style: 'width:auto' }), ' ', p.code,
      el('div', { class: 'muted' }, p.description))));
  }
}

async function loadUsers() {
  const users = (await api('GET', '/admin/users', null, token)).data;
  $('users').replaceChildren(...users.map((u) => {
    const actions = el('td');
    if (u.id !== me.id) {
      actions.append(el('button', { type: 'button', class: 'secondary',
        onclick: () => patchUser(u.id, { is_active: !u.is_active }) }, u.is_active ? 'Заблокировать' : 'Разблокировать'));
      if (can('users:manage')) {
        const sel = el('select', { style: 'width:auto;margin-left:6px' }, ...roles.map((r) => {
          const o = el('option', { value: r.name }, r.name); if (r.name === u.role) o.selected = true; return o;
        }));
        sel.onchange = () => patchUser(u.id, { role: sel.value, ...(roles.find((r) => r.name === sel.value)?.needs_shop && !u.shop_id ? { shop_id: 1 } : {}) });
        actions.append(sel);
      }
    }
    return el('tr', {}, el('td', {}, u.id), el('td', {}, u.username), el('td', {}, u.role),
      el('td', {}, u.shop_id ?? '—'), el('td', {}, u.is_active ? 'да' : 'нет'),
      el('td', { class: 'muted' }, u.last_login_at ? new Date(u.last_login_at).toLocaleString('ru-RU') : '—'), actions);
  }));
}

async function patchUser(id, body) {
  try { await api('PATCH', '/admin/users/' + id, body, token); $('usersMsg').replaceChildren(); }
  catch (e) { showMsg($('usersMsg'), e.message, false); }
  await loadUsers();
}

$('userForm').onsubmit = async (ev) => {
  ev.preventDefault();
  const f = ev.target.elements;
  const body = { username: f.username.value.trim(), password: f.password.value, role: f.role.value };
  if (can('users:manage') && roles.find((r) => r.name === body.role)?.needs_shop) body.shop_id = Number(f.shop_id.value);
  try {
    await api('POST', '/admin/users', body, token);
    ev.target.reset(); showMsg($('userFormMsg'), 'Пользователь создан', true); await loadUsers();
  } catch (e) { showMsg($('userFormMsg'), e.message, false); }
};

$('roleForm').onsubmit = async (ev) => {
  ev.preventDefault();
  const f = ev.target.elements;
  const permissions = [...ev.target.querySelectorAll('input[name=perm]:checked')].map((c) => c.value);
  try {
    await api('POST', '/admin/roles', { name: f.name.value, description: f.description.value,
      needs_shop: f.needs_shop.value === 'true', permissions }, token);
    ev.target.reset(); showMsg($('roleMsg'), 'Роль создана', true); await loadRoles(); await loadUsers();
  } catch (e) { showMsg($('roleMsg'), e.message, false); }
};

if (token) enter().catch(() => sessionStorage.removeItem('shopToken'));
