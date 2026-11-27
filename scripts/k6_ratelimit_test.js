import http from 'k6/http';
import { check } from 'k6';
import { Counter } from 'k6/metrics';

const rateLimitHits = new Counter('rate_limit_hits');
const BASE_URL = 'http://localhost:8080/api/v1';

export const options = {
    // 1 IP gửi 50 requests trong 1 giây để kích hoạt rate limit (burst=20)
    vus: 1,
    iterations: 50,
};

export default function () {
    const res = http.get(`${BASE_URL}/exam-sessions`);

    if (res.status === 429) {
        rateLimitHits.add(1);
        console.log('Rate limit hit! Response:', res.body);
    }

    check(res, {
        'status is 200 or 429': (r) => r.status === 200 || r.status === 429,
    });
    // Không sleep để gửi nhanh nhất có thể
}
