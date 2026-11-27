import http from 'k6/http';
import { check } from 'k6';
import exec from 'k6/execution';
import { SharedArray } from 'k6/data';
import crypto from 'k6/crypto';
import { Counter } from 'k6/metrics';

// Coi HTTP 409 (Hết ghế) là response hợp lệ trong kịch bản Flash Sale để không làm sai metric http_req_failed
http.setResponseCallback(http.expectedStatuses({ min: 200, max: 299 }, 409));

// Đọc danh sách user được tạo từ `make ltfs` (k6_flashsale_setup.go)
const rawUsers = new SharedArray('flashsale_users', function () {
    return JSON.parse(open('./flashsale_users.json'));
});
const candidates = rawUsers.filter((u) => u.role !== 'admin');

const BASE_URL = __ENV.BASE_URL || 'http://localhost:8080/api/v1';
const checksumKey = __ENV.PAY_OS_CHECKSUM_KEY || "16daddd823fb554d17fc26bb8a769d20ef30620eaa546c1a0398a724cd5be90b";

const successfulBookings = new Counter('successful_bookings');
const rejectedOutOfSeats = new Counter('rejected_out_of_seats_409');
const paymentsCreated = new Counter('payments_created');
const paymentsConfirmed = new Counter('payments_confirmed');
const rateLimitCount = new Counter('rate_limit_429_count');
const serverErrorCount = new Counter('server_errors_5xx');

const EXPECTED_SEATS = parseInt(__ENV.EXPECTED_SEATS || '5', 10);
const ITERATIONS = Math.min(
    parseInt(__ENV.K6_ITERATIONS || String(candidates.length), 10),
    candidates.length
);
const VUS = Math.min(
    parseInt(__ENV.K6_VUS || '500', 10),
    Math.max(ITERATIONS, 1)
);

export const options = {
    scenarios: {
        flashsale_test: {
            executor: 'shared-iterations',
            vus: VUS,               // ← Số thí sinh bấm đăng ký đồng thời (mặc định 500)
            iterations: ITERATIONS, // ← Tổng số thí sinh tham gia tranh ghế (mặc định = 2,000)
            maxDuration: __ENV.K6_MAX_DURATION || '3m',
        },
    },
    thresholds: {
        // Đảm bảo KHÔNG BAO GIỜ oversell vượt quá số ghế cấu hình (mặc định 5 ghế)
        'successful_bookings': ['count>0', `count<=${EXPECTED_SEATS}`],
        'server_errors_5xx': ['count==0'],
        'http_req_failed': ['rate<0.05'],
        'http_req_duration{name:book_seat}': ['p(95)<5000'],
    },
};

function buildSignedWebhookPayload(orderCode, amount, regID) {
    const webhookData = {
        orderCode: orderCode,
        amount: amount,
        description: `HSK-${regID}`,
        accountNumber: '123456789',
        reference: `K6FS-${orderCode}`,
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
        'Idempotency-Key': `fs-${user.account_id}-${index}`,
    };

    // Bước 1: Hàng nghìn thí sinh cùng giành ghế (FOR UPDATE SKIP LOCKED)
    const bookRes = http.post(
        `${BASE_URL}/me/registrations`,
        JSON.stringify({ exam_session_id: user.exam_session_id }),
        {
            headers: authHeaders,
            timeout: '15s',
            tags: { name: 'book_seat' },
        }
    );

    if (bookRes.status === 409) {
        rejectedOutOfSeats.add(1);
        check(bookRes, {
            'flashsale: 409 hết ghế hợp lệ': (r) => r.status === 409,
        });
        return;
    }

    if (bookRes.status === 429) {
        rateLimitCount.add(1);
        return;
    }

    if (bookRes.status >= 500 || bookRes.status === 0) {
        serverErrorCount.add(1);
        console.error(`VU ${__VU}: Đặt chỗ lỗi ${bookRes.status} - ${bookRes.body}`);
        return;
    }

    const bookedOK = check(bookRes, {
        'flashsale: đặt chỗ thành công (201/200)': (r) => r.status === 201 || r.status === 200,
    });
    if (!bookedOK) {
        return;
    }

    let regID = null;
    try {
        regID = JSON.parse(bookRes.body)?.data?.id;
    } catch (_) {
        regID = null;
    }
    if (!regID) {
        return;
    }

    successfulBookings.add(1);

    // Bước 2: Thí sinh giữ được ghế tiến hành tạo link thanh toán PayOS
    const createPayRes = http.post(
        `${BASE_URL}/payments/payos/create`,
        JSON.stringify({
            exam_registration_id: regID,
            return_url: 'http://localhost:3000/payment/success',
            cancel_url: 'http://localhost:3000/payment/cancel',
        }),
        {
            headers: {
                'Content-Type': 'application/json',
                'Authorization': `Bearer ${user.token}`,
            },
            timeout: '15s',
            tags: { name: 'create_payment' },
        }
    );

    if (createPayRes.status === 429) {
        rateLimitCount.add(1);
        return;
    }
    if (createPayRes.status >= 500 || createPayRes.status === 0) {
        serverErrorCount.add(1);
        console.error(`VU ${__VU}: CreatePayOSLink lỗi ${createPayRes.status} - ${createPayRes.body}`);
        return;
    }

    let payData = null;
    try {
        payData = JSON.parse(createPayRes.body)?.data;
    } catch (_) {
        payData = null;
    }

    const payOK = check(createPayRes, {
        'flashsale payment: 201 Created': (r) => r.status === 201,
        'flashsale payment: has transaction_ref': () => Boolean(payData?.transaction_ref),
    });
    if (!payOK || !payData?.transaction_ref) {
        return;
    }
    paymentsCreated.add(1);

    // Bước 3: Bắn Webhook PayOS xác nhận thanh toán thành công -> chuyển ghế sang 'booked'
    const orderCode = parseInt(payData.transaction_ref, 10);
    const amount = payData.amount;
    const whPayload = buildSignedWebhookPayload(orderCode, amount, regID);

    const whRes = http.post(`${BASE_URL}/payments/callback`, whPayload, {
        headers: { 'Content-Type': 'application/json' },
        timeout: '10s',
        tags: { name: 'webhook_callback' },
    });

    if (whRes.status === 200) {
        paymentsConfirmed.add(1);
    } else if (whRes.status >= 500 || whRes.status === 0) {
        serverErrorCount.add(1);
        console.error(`VU ${__VU}: Webhook lỗi ${whRes.status} - ${whRes.body}`);
    }

    check(whRes, {
        'flashsale webhook: 200 OK': (r) => r.status === 200,
    });
}
