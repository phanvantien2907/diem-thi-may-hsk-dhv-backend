import http from 'k6/http';
import { check, sleep } from 'k6';
import { Rate } from 'k6/metrics';

const BASE_URL = 'http://localhost:8080/api/v1';
const rateLimitRate = new Rate('rate_limited');

export const options = {
    // 10 users gửi OCR request đồng thời (giới hạn server là 4 workers)
    vus: 10,
    duration: '1m',
    thresholds: {
        'http_req_duration': ['p(90)<10000'], // OCR mất ~5-15s
        'http_req_failed': ['rate<0.1'],
    },
};

export default function () {
    const TOKEN = __ENV.AUTH_TOKEN;
    const headers = { 'Authorization': `Bearer ${TOKEN}` };

    // Upload ảnh CCCD (cần chuẩn bị file test)
    const formData = {
        file: http.file(open('./test_cccd.jpg', 'b'), 'test_cccd.jpg', 'image/jpeg'),
        side: 'front',
    };

    const uploadRes = http.post(`${BASE_URL}/cccd/upload`, formData, { headers });

    if (uploadRes.status === 429) {
        rateLimitRate.add(1);
        console.log(`VU ${__VU}: Rate limited (3 req/min per account)`);
        sleep(20); // Chờ rate limit reset
        return;
    }

    check(uploadRes, {
        'upload: 202 Accepted': (r) => r.status === 202,
    });

    if (uploadRes.status === 202) {
        const jobId = JSON.parse(uploadRes.body)?.data?.request_id;
        if (jobId) {
            // Poll kết quả
            for (let i = 0; i < 20; i++) {
                sleep(2);
                const jobRes = http.get(`${BASE_URL}/cccd/jobs/${jobId}`, { headers });
                const body = JSON.parse(jobRes.body);
                if (body?.data?.status === 'COMPLETED' || body?.data?.status === 'FAILED') {
                    console.log(`VU ${__VU}: Job ${jobId} - ${body?.data?.status}`);
                    break;
                }
            }
        }
    }

    sleep(5);
}
