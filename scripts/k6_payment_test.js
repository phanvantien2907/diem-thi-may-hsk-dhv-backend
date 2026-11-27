import http from 'k6/http';
import { check } from 'k6';
import exec from 'k6/execution';
import { SharedArray } from 'k6/data';
import crypto from 'k6/crypto';
import { Counter } from 'k6/metrics';

// Đọc danh sách user + registration_id được tạo từ `make ltps` (k6_payment_setup.go)
const rawUsers = new SharedArray('payment_users', function () {
    return JSON.parse(open('./payment_users.json'));
});
const candidates = rawUsers.filter((u) => u.role !== 'admin' && u.registration_id);

const BASE_URL = __ENV.BASE_URL || 'http://localhost:8080/api/v1';
const checksumKey = __ENV.PAY_OS_CHECKSUM_KEY || "16daddd823fb554d17fc26bb8a769d20ef30620eaa546c1a0398a724cd5be90b";

const paymentsCreated = new Counter('payments_created');
const webhooksConfirmed = new Counter('webhooks_confirmed');
const conflictCount = new Counter('conflict_409_count');
const rateLimitCount = new Counter('rate_limit_429_count');
const signatureErrorCount = new Counter('signature_401_count');
const serverErrorCount = new Counter('server_errors_5xx');

const ITERATIONS = Math.min(
    parseInt(__ENV.K6_ITERATIONS || String(candidates.length), 10),
    candidates.length
);
const VUS = Math.min(
    parseInt(__ENV.K6_VUS || '200', 10),
    Math.max(ITERATIONS, 1)
);

export const options = {
    scenarios: {
        payment_webhook_test: {
            executor: 'shared-iterations',
            vus: VUS,               // ← Số VU chạy đồng thời (mặc định 200)
            iterations: ITERATIONS, // ← Tổng số lượt thanh toán + webhook (tối đa = số candidate trong payment_users.json)
            maxDuration: __ENV.K6_MAX_DURATION || '5m',
        },
    },
    thresholds: {
        'server_errors_5xx': ['count==0'],
        'signature_401_count': ['count==0'],
        'http_req_duration{name:create_payment}': ['p(95)<5000'],
        'http_req_duration{name:webhook_callback}': ['p(95)<2000'],
    },
};

function buildSignedWebhookPayload(orderCode, amount, regID) {
    const webhookData = {
        orderCode: orderCode,
        amount: amount,
        description: `HSK-${regID}`,
        accountNumber: '123456789',
        reference: `K6PAY-${orderCode}`,
        transactionDateTime: '2026-11-26 21:00:00',
        currency: 'VND',
        paymentLinkId: `link-${orderCode}`,
        code: '00',
        desc: 'success',
        counterAccountBankId: 'VCB',
        counterAccountBankName: 'Vietcombank',
        counterAccountName: 'NGUYEN VAN A',
        counterAccountNumber: '987654321',
        virtualAccountName: 'HSK VINH',
        virtualAccountNumber: '11223344',
    };

    const sortedKeys = Object.keys(webhookData).sort();
    const sigParts = [];
    for (let i = 0; i < sortedKeys.length; i++) {
        const k = sortedKeys[i];
        sigParts.push(`${k}=${webhookData[k]}`);
    }
    const signature = crypto.hmac('sha256', checksumKey, sigParts.join('&'), 'hex');

    return JSON.stringify({
        code: '00',
        desc: 'success',
        success: true,
        data: webhookData,
        signature: signature,
    });
}

export default function () {
    const index = exec.scenario.iterationInTest;
    const user = candidates[index];
    if (!user) {
        return;
    }

    const authHeaders = {
        'Content-Type': 'application/json',
        'Authorization': `Bearer ${user.token}`,
    };

    // Bước 1: Tạo giao dịch + link thanh toán PayOS (yêu cầu đủ return_url & cancel_url)
    const createPayload = JSON.stringify({
        exam_registration_id: user.registration_id,
        return_url: 'http://localhost:3000/payment/success',
        cancel_url: 'http://localhost:3000/payment/cancel',
    });

    const createRes = http.post(`${BASE_URL}/payments/payos/create`, createPayload, {
        headers: authHeaders,
        timeout: '15s',
        tags: { name: 'create_payment' },
    });

    if (createRes.status === 429) {
        rateLimitCount.add(1);
        return;
    }
    if (createRes.status === 409) {
        conflictCount.add(1);
        return;
    }
    if (createRes.status >= 500 || createRes.status === 0) {
        serverErrorCount.add(1);
        console.error(`VU ${__VU}: CreatePayOSLink lỗi ${createRes.status} - ${createRes.body}`);
        return;
    }

    let payData = null;
    try {
        payData = JSON.parse(createRes.body)?.data;
    } catch (_) {
        payData = null;
    }

    const createOK = check(createRes, {
        'create payment: status 201': (r) => r.status === 201,
        'create payment: has transaction_ref & checkout_url': () => Boolean(payData?.transaction_ref && payData?.checkout_url),
    });
    if (!createOK || !payData?.transaction_ref) {
        return;
    }
    paymentsCreated.add(1);

    // Bước 2: Ký HMAC-SHA256 và bắn Webhook PayOS callback xác nhận giao dịch
    const orderCode = parseInt(payData.transaction_ref, 10);
    const amount = payData.amount;
    const webhookPayload = buildSignedWebhookPayload(orderCode, amount, user.registration_id);

    const whRes = http.post(`${BASE_URL}/payments/callback`, webhookPayload, {
        headers: { 'Content-Type': 'application/json' },
        timeout: '10s',
        tags: { name: 'webhook_callback' },
    });

    if (whRes.status === 401) {
        signatureErrorCount.add(1);
        console.error('Webhook 401: PAY_OS_CHECKSUM_KEY không khớp với checksumKey trong k6_payment_test.js');
    } else if (whRes.status === 429) {
        rateLimitCount.add(1);
    } else if (whRes.status >= 500 || whRes.status === 0) {
        serverErrorCount.add(1);
        console.error(`VU ${__VU}: Webhook lỗi ${whRes.status} - ${whRes.body}`);
    } else if (whRes.status === 200) {
        webhooksConfirmed.add(1);
    }

    check(whRes, {
        'webhook callback: status 200': (r) => r.status === 200,
    });
}
