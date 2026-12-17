// Витрина покупателя: поиск ближайших магазинов → букеты → заказ → отслеживание.
let loc = null, shop = null, bouquet = null;
const $ = (id) => document.getElementById(id);

function setLoc(lat, lon, label) {
  loc = { lat, lon };
  $('coords').textContent = `Точка доставки: ${lat.toFixed(4)}, ${lon.toFixed(4)} (${label})`;
}

$('geoBtn').onclick = () => {
  if (!navigator.geolocation) return showMsg($('shopsMsg'), 'Геолокация недоступна, выберите район', false);
  navigator.geolocation.getCurrentPosition(
    (p) => { setLoc(p.coords.latitude, p.coords.longitude, 'геолокация'); findShops(); },
    () => showMsg($('shopsMsg'), 'Не удалось получить геолокацию, выберите район', false));
};

$('findBtn').onclick = () => {
  const [lat, lon] = $('district').value.split(',').map(Number);
  setLoc(lat, lon, $('district').selectedOptions[0].textContent);
  findShops();
};

async function findShops() {
  $('shops').replaceChildren(); $('shopsMsg').replaceChildren();
  $('bouquetsSection').classList.add('hidden'); $('orderSection').classList.add('hidden');
  try {
    const { data, headers } = await api('GET', `/shops/nearby?lat=${loc.lat}&lon=${loc.lon}`);
    if (!data.length) return showMsg($('shopsMsg'), 'Рядом нет магазинов, которые доставляют в эту точку', false);
    for (const s of data) {
      $('shops').append(el('div', { class: 'card', onclick: (e) => selectShop(s, e.currentTarget) },
        el('strong', {}, s.name), el('div', { class: 'muted' }, s.address),
        el('div', {}, `${s.distance_km} км · доставка до ${s.delivery_radius_km} км`)));
    }
    $('shopsMsg').append(el('p', { class: 'muted' }, 'Источник гео-поиска: ' + headers.get('X-Geo-Source')));
  } catch (e) { showMsg($('shopsMsg'), e.message, false); }
}

async function selectShop(s, card) {
  shop = s; bouquet = null;
  document.querySelectorAll('#shops .card').forEach((c) => c.classList.remove('selected'));
  card.classList.add('selected');
  $('shopName').textContent = s.name;
  $('bouquets').replaceChildren();
  $('orderSection').classList.add('hidden');
  try {
    const { data, headers } = await api('GET', `/shops/${s.id}/bouquets`);
    $('cacheInfo').textContent = 'Кеш: ' + headers.get('X-Cache');
    for (const b of data) {
      $('bouquets').append(el('div', { class: 'card', onclick: (e) => selectBouquet(b, e.currentTarget) },
        el('strong', {}, b.name), el('div', { class: 'muted' }, b.description),
        el('div', { class: 'price' }, b.price_rub.toLocaleString('ru-RU') + ' ₽')));
    }
    $('bouquetsSection').classList.remove('hidden');
  } catch (e) { showMsg($('shopsMsg'), e.message, false); }
}

function selectBouquet(b, card) {
  bouquet = b;
  document.querySelectorAll('#bouquets .card').forEach((c) => c.classList.remove('selected'));
  card.classList.add('selected');
  const d = new Date(); d.setDate(d.getDate() + 1);
  $('orderForm').delivery_date.value = d.toISOString().slice(0, 10);
  $('orderSection').classList.remove('hidden');
  $('orderMsg').replaceChildren();
}

$('orderForm').onsubmit = async (ev) => {
  ev.preventDefault();
  const f = Object.fromEntries(new FormData(ev.target));
  const body = { ...f, shop_id: shop.id, bouquet_id: bouquet.id, lat: loc.lat, lon: loc.lon };
  try {
    const { data } = await api('POST', '/orders', body);
    showMsg($('orderMsg'), `Заказ №${data.id} оформлен! Код отслеживания: ${data.tracking_code}`, true);
    $('trackCode').value = data.tracking_code;
  } catch (e) { showMsg($('orderMsg'), 'Ошибка: ' + e.message, false); }
};

$('trackBtn').onclick = async () => {
  const code = $('trackCode').value.trim();
  if (!code) return;
  try {
    const { data } = await api('GET', '/orders/track/' + encodeURIComponent(code));
    showMsg($('trackMsg'), `Заказ №${data.id} «${data.bouquet_name}»: ${STATUS_RU[data.status] || data.status}. ` +
      `Доставка ${data.delivery_date}, ${data.delivery_slot}`, true);
  } catch (e) { showMsg($('trackMsg'), e.message, false); }
};
