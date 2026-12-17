// Кабинет магазина: заказы и смена статусов, CRUD букетов, уведомления.
// Токен хранится только в sessionStorage (стирается при закрытии вкладки).
const $ = (id) => document.getElementById(id);
let token = sessionStorage.getItem('shopToken');

const NEXT = { new: ['assembling', 'cancelled'], assembling: ['delivering', 'cancelled'], delivering: ['done'] };

$('loginBtn').onclick = async () => {
  token = $('token').value.trim();
  try { await enter(); sessionStorage.setItem('shopToken', token); }
  catch (e) { token = null; showMsg($('loginMsg'), 'Ошибка входа: ' + e.message, false); }
};
$('logoutBtn').onclick = () => { sessionStorage.removeItem('shopToken'); location.reload(); };
$('refreshBtn').onclick = () => loadAll();

async function enter() {
  const { data } = await api('GET', '/my/shop', null, token);
  $('shopTitle').textContent = '— ' + data.name;
  $('loginSection').classList.add('hidden');
  $('cabinet').classList.remove('hidden');
  await loadAll();
}

async function loadAll() { await Promise.all([loadOrders(), loadBouquets(), loadNotifications()]); }

async function loadOrders() {
  try {
    const { data } = await api('GET', '/my/orders', null, token);
    $('orders').replaceChildren(...data.map((o) => {
      const actions = el('td');
      for (const st of NEXT[o.status] || []) {
        actions.append(el('button', { type: 'button', class: st === 'cancelled' ? 'secondary' : '',
          onclick: () => setStatus(o.id, st) }, '→ ' + STATUS_RU[st]), ' ');
      }
      return el('tr', {},
        el('td', {}, o.id, el('div', { class: 'muted' }, o.tracking_code)),
        el('td', {}, o.bouquet_name, el('div', { class: 'muted' }, o.price_rub + ' ₽')),
        el('td', {}, o.customer_name, el('div', { class: 'muted' }, o.customer_phone)),
        el('td', {}, o.address, el('div', { class: 'muted' }, `${o.delivery_date} ${o.delivery_slot}`)),
        el('td', {}, el('span', { class: 'badge' }, STATUS_RU[o.status] || o.status)),
        actions);
    }));
  } catch (e) { showMsg($('ordersMsg'), e.message, false); }
}

async function setStatus(id, status) {
  try { await api('PATCH', `/my/orders/${id}/status`, { status }, token); $('ordersMsg').replaceChildren(); }
  catch (e) { showMsg($('ordersMsg'), e.message, false); }
  setTimeout(loadAll, 300); // даём уведомлению пройти через брокер
}

async function loadBouquets() {
  const { data } = await api('GET', '/my/bouquets', null, token);
  $('bouquets').replaceChildren(...data.map((b) => el('tr', {},
    el('td', {}, b.id), el('td', {}, b.name, el('div', { class: 'muted' }, b.description)),
    el('td', {}, b.price_rub + ' ₽'), el('td', {}, b.in_stock ? 'да' : 'нет'),
    el('td', {},
      el('button', { type: 'button', class: 'secondary', onclick: () => editBouquet(b) }, 'Изменить'), ' ',
      el('button', { type: 'button', class: 'secondary', onclick: () => deleteBouquet(b.id) }, 'Удалить')))));
}

function editBouquet(b) {
  const f = $('bouquetForm').elements;
  f.id.value = b.id; f.name.value = b.name; f.description.value = b.description;
  f.price_rub.value = b.price_rub; f.in_stock.value = String(b.in_stock);
  $('saveBtn').textContent = 'Сохранить';
}

async function deleteBouquet(id) {
  if (!confirm('Удалить букет #' + id + '?')) return;
  try { await api('DELETE', '/my/bouquets/' + id, null, token); await loadBouquets(); }
  catch (e) { showMsg($('bouquetMsg'), e.message, false); }
}

$('bouquetForm').onsubmit = async (ev) => {
  ev.preventDefault();
  const form = ev.target, f = form.elements;
  const body = { name: f.name.value, description: f.description.value,
    price_rub: Number(f.price_rub.value), in_stock: f.in_stock.value === 'true' };
  try {
    if (f.id.value) await api('PUT', '/my/bouquets/' + f.id.value, body, token);
    else await api('POST', '/my/bouquets', body, token);
    form.reset(); f.id.value = ''; $('saveBtn').textContent = 'Добавить';
    showMsg($('bouquetMsg'), 'Сохранено', true);
    await loadBouquets();
  } catch (e) { showMsg($('bouquetMsg'), e.message, false); }
};

async function loadNotifications() {
  const { data } = await api('GET', '/my/notifications', null, token);
  $('notifications').replaceChildren(...data.map((n) => el('tr', {},
    el('td', { class: 'muted' }, new Date(n.created_at).toLocaleString('ru-RU')),
    el('td', {}, n.recipient), el('td', {}, n.message))));
}

if (token) enter().catch(() => sessionStorage.removeItem('shopToken'));
