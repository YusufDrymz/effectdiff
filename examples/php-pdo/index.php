<?php
// A small order service: plain PDO for MySQL, phpredis and the curl extension.

$db = new PDO(
    sprintf('mysql:host=%s;port=%s;dbname=%s', getenv('DB_HOST'), getenv('DB_PORT'), getenv('DB_NAME')),
    getenv('DB_USER'),
    getenv('DB_PASSWORD'),
    // Prepared on the server, not put together in PHP.
    [PDO::ATTR_EMULATE_PREPARES => false],
);

function cache(): Redis
{
    $url = parse_url(getenv('REDIS_URL'));
    $redis = new Redis();
    $redis->connect($url['host'], $url['port']);
    return $redis;
}

function query(PDO $db, string $sql, array $args = []): PDOStatement
{
    $statement = $db->prepare($sql);
    $statement->execute($args);
    return $statement;
}

function post(string $url, array $body): array
{
    $curl = curl_init($url);
    curl_setopt_array($curl, [
        CURLOPT_POSTFIELDS => json_encode($body),
        CURLOPT_HTTPHEADER => ['Content-Type: application/json'],
        CURLOPT_RETURNTRANSFER => true,
    ]);
    // libcurl reads the proxy variables by itself, but not this one.
    if ($bundle = getenv('CURL_CA_BUNDLE')) {
        curl_setopt($curl, CURLOPT_CAINFO, $bundle);
    }
    $answer = curl_exec($curl);
    $status = curl_getinfo($curl, CURLINFO_RESPONSE_CODE);
    if ($answer === false || $status >= 300) {
        throw new RuntimeException("$url: $status " . curl_error($curl));
    }
    return json_decode($answer, true);
}

function audit(PDO $db, int $id, string $action): void
{
    query($db, 'INSERT INTO audit (order_id, action) VALUES (?, ?)', [$id, $action]);
}

function charge(int $id, int $amount): array
{
    return post(getenv('PAYMENTS_URL') . '/charges', ['order' => $id, 'amount' => $amount]);
}

function reply(int $status, mixed $body = null): void
{
    http_response_code($status);
    if ($body !== null) {
        header('Content-Type: application/json');
        echo json_encode($body);
    }
}

$method = $_SERVER['REQUEST_METHOD'];
$path = parse_url($_SERVER['REQUEST_URI'], PHP_URL_PATH);
$id = preg_match('#^/orders/(\d+)$#', $path, $match) ? (int) $match[1] : null;
const COLUMNS = 'SELECT id, sku, quantity, status FROM orders';

if ($path === '/healthz') {
    query($db, 'SELECT 1');
} elseif ($method === 'POST' && $path === '/orders') {
    ['sku' => $sku, 'quantity' => $quantity] = json_decode(file_get_contents('php://input'), true);
    query($db, 'INSERT INTO orders (sku, quantity, status) VALUES (?, ?, ?)', [$sku, $quantity, 'new']);
    $id = (int) $db->lastInsertId();
    $status = charge($id, $quantity * 500)['status'];
    query($db, 'UPDATE orders SET status = ? WHERE id = ?', [$status, $id]);
    post(getenv('EVENTS_URL') . '/events', ['order' => $id, 'event' => 'created']);
    audit($db, $id, 'created');
    reply(201, ['id' => $id, 'sku' => $sku, 'quantity' => $quantity, 'status' => $status]);
} elseif ($method === 'GET' && $path === '/orders') {
    reply(200, query($db, COLUMNS . ' ORDER BY id')->fetchAll(PDO::FETCH_ASSOC));
} elseif ($method === 'GET' && $id !== null) {
    $cache = cache();
    if ($cached = $cache->get("order:$id")) {
        reply(200, json_decode($cached, true));
    } elseif ($order = query($db, COLUMNS . ' WHERE id = ?', [$id])->fetch(PDO::FETCH_ASSOC)) {
        $cache->setex("order:$id", 60, json_encode($order));
        reply(200, $order);
    } else {
        reply(404);
    }
} elseif ($method === 'DELETE' && $id !== null) {
    query($db, 'DELETE FROM orders WHERE id = ?', [$id]);
    audit($db, $id, 'deleted');
    cache()->del("order:$id");
    reply(204);
} else {
    reply(404);
}
