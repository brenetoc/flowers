// Нагрузочный тест (этап 6): k6 → WAF (TLS) → HAProxy → 3 реплики gateway → 3 реплики catalog.
// Сценарий покупателя: поиск магазинов рядом, просмотр каталога, отслеживание заказа,
// иногда — оформление заказа.
import http from 'k6/http';
import { check, sleep } from 'k6';
import { Counter } from 'k6/metrics';

const BASE = __ENV.BASE_URL || 'https://waf:8443';
const instances = new Counter('responses_by_instance');

export const options = {
  stages: [
    { duration: '20s', target: 30 },   // разгон до 30 виртуальных пользователей
    { duration: '40s', target: 30 },   // стабильная нагрузка
    { duration: '10s', target: 0 },    // спад
  ],
  thresholds: {
    http_req_failed: ['rate<0.01'],                 // ошибок меньше 1%
    http_req_duration: ['p(95)<500', 'p(99)<1000'], // 95% ответов быстрее 0,5 с
  },
  summaryTrendStats: ['avg', 'min', 'med', 'p(90)', 'p(95)', 'p(99)', 'max'],
};

const points = [
  [55.7520, 37.5990], [55.8000, 37.5150], [55.7420, 37.6560], [55.6700, 37.4900],
];

function tomorrow() {
  const d = new Date(Date.now() + 24 * 3600 * 1000);
  return d.toISOString().slice(0, 10);
}

export default function () {
  const [lat, lon] = points[Math.floor(Math.random() * points.length)];

  const nearby = http.get(`${BASE}/api/shops/nearby?lat=${lat}&lon=${lon}`, { tags: { name: 'nearby' } });
  check(nearby, { 'nearby 200': (r) => r.status === 200 });

  const shopId = 1 + Math.floor(Math.random() * 4);
  const cat = http.get(`${BASE}/api/shops/${shopId}/bouquets`, { tags: { name: 'bouquets' } });
  check(cat, { 'bouquets 200': (r) => r.status === 200 });
  // Какая реплика gateway и catalog ответила — видно по заголовку X-Instance.
  (cat.headers['X-Instance'] || '').split(',').forEach((i) => instances.add(1, { instance: i.trim() }));

  if (Math.random() < 0.1) {
    const order = http.post(`${BASE}/api/orders`, JSON.stringify({
      shop_id: 1, bouquet_id: 1, customer_name: 'Нагрузочный тест', customer_phone: '+79990000000',
      address: 'Москва, Арбат', lat: 55.752, lon: 37.599, delivery_date: tomorrow(), delivery_slot: '12-15',
    }), { headers: { 'Content-Type': 'application/json' }, tags: { name: 'order' } });
    check(order, { 'order 201': (r) => r.status === 201 });
  }
  sleep(0.5 + Math.random());
}
