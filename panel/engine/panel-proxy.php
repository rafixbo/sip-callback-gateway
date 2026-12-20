<?php
// SIP admin panel proxy: panel unix socket e chole (Serv00 port limit),
// ei script website diye panel ta khule dey.
$sock = '/usr/home/youruser/sip-engine/panel.sock';
$path = isset($_GET['p']) ? $_GET['p'] : '/';
if ($path === '' || $path[0] !== '/') $path = '/' . $path;
$qs = $_SERVER['QUERY_STRING'];
$qs = preg_replace('/(^|&)p=[^&]*/', '', $qs);
$url = 'http://localhost' . $path . ($qs !== '' ? '?' . ltrim($qs, '&') : '');
$ch = curl_init($url);
curl_setopt($ch, CURLOPT_UNIX_SOCKET_PATH, $sock);
curl_setopt($ch, CURLOPT_RETURNTRANSFER, true);
curl_setopt($ch, CURLOPT_HEADER, true);
curl_setopt($ch, CURLOPT_CUSTOMREQUEST, $_SERVER['REQUEST_METHOD']);
$body = file_get_contents('php://input');
if ($body !== '' && $body !== false) curl_setopt($ch, CURLOPT_POSTFIELDS, $body);
$headers = [];
if (isset($_SERVER['CONTENT_TYPE'])) $headers[] = 'Content-Type: ' . $_SERVER['CONTENT_TYPE'];
if (isset($_SERVER['HTTP_COOKIE'])) $headers[] = 'Cookie: ' . $_SERVER['HTTP_COOKIE'];
curl_setopt($ch, CURLOPT_HTTPHEADER, $headers);
$resp = curl_exec($ch);
if ($resp === false) {
    http_response_code(502);
    echo 'Panel offline: ' . curl_error($ch);
    exit;
}
$hsize = curl_getinfo($ch, CURLINFO_HEADER_SIZE);
$code = curl_getinfo($ch, CURLINFO_RESPONSE_CODE);
$head = substr($resp, 0, $hsize);
$data = substr($resp, $hsize);
http_response_code($code);
foreach (explode("\r\n", $head) as $line) {
    if (preg_match('/^(Content-Type|Set-Cookie):/i', $line)) header($line, false);
}
// Panel er absolute API path gula proxy diye ghurao
$data = str_replace("'/api/", "'/panel.php?p=/api/", $data);
$data = str_replace('"/api/', '"/panel.php?p=/api/', $data);
$data = str_replace('`/api/', '`/panel.php?p=/api/', $data);
echo $data;
