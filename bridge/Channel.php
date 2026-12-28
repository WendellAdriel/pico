<?php

declare(strict_types=1);

namespace Pico\Bridge;

use RuntimeException;
use Throwable;

/**
 * Length-prefixed JSON conversation with Pico. Calls nest: while waiting for a reply,
 * the host answers any call Pico makes back, so callbacks in both directions cannot deadlock.
 */
final class Channel
{
    /** @var int */
    private $nextId = 0;

    /** @var array<string, callable(mixed, Channel): mixed> */
    private $methods = [];

    /** @var resource */
    private $socket;

    /** @param resource $socket */
    public function __construct($socket)
    {
        $this->socket = $socket;
    }

    public static function connect(string $address, string $token): self
    {
        $socket = stream_socket_client('tcp://'.$address, $code, $message, 10);
        if ($socket === false) {
            throw new RuntimeException("Cannot reach Pico at {$address}: {$message}");
        }
        $channel = new self($socket);
        $channel->write(['token' => $token, 'php' => PHP_VERSION]);

        return $channel;
    }

    /** @param callable(mixed, Channel): mixed $method */
    public function register(string $name, callable $method): void
    {
        $this->methods[$name] = $method;
    }

    /** Answers Pico's calls until Pico finishes. Shutdown functions and destructors can still call Pico after it. */
    public function serve(): void
    {
        while (($message = $this->read()) !== null) {
            if ($message['type'] === 'finish') {
                return;
            }
            if ($message['type'] !== 'call') {
                throw new RuntimeException("Unexpected {$message['type']} message outside a call");
            }
            $this->answer($message);
        }
    }

    /**
     * Calls a Go handler and returns its result. A failed script dispatch is thrown as Composer's
     * ScriptExecutionException, and any other Go error as a GoError.
     *
     * @param mixed $params
     * @return mixed
     */
    public function call(string $method, $params = null)
    {
        $id = ++$this->nextId;
        $this->write(['id' => $id, 'type' => 'call', 'method' => $method, 'params' => $params]);

        while (($message = $this->read()) !== null) {
            if ($message['type'] === 'call') {
                $this->answer($message);

                continue;
            }
            if ($message['id'] !== $id) {
                throw new RuntimeException("Reply {$message['id']} while waiting for {$id}");
            }
            if ($message['type'] === 'error') {
                $error = $message['error'];
                if ($error['class'] === 'Composer\\EventDispatcher\\ScriptExecutionException') {
                    throw new \Composer\EventDispatcher\ScriptExecutionException($error['message'], $error['code'] ?? 0);
                }

                throw new GoError($error['message'], $error['code'] ?? 0);
            }

            return $message['result'] ?? null;
        }

        throw new RuntimeException('Pico closed the connection during a call');
    }

    /**
     * Answers one call. The method gets the parameters by reference, so it can drop the parts it is done with,
     * such as a pool's package dumps, while it builds what it needs from them.
     *
     * @param array{id: int, method: string, params?: mixed} $call
     */
    private function answer(array &$call): void
    {
        $method = $this->methods[$call['method']] ?? null;
        try {
            if ($method === null) {
                throw new RuntimeException("Unknown bridge method {$call['method']}");
            }
            $call['params'] = $call['params'] ?? null;
            $result = $method($call['params'], $this);
            $this->write(['id' => $call['id'], 'type' => 'result', 'result' => $result]);
        } catch (Throwable $exception) {
            $this->write(['id' => $call['id'], 'type' => 'error', 'error' => [
                'class' => get_class($exception),
                'message' => $exception->getMessage(),
                'code' => self::exitCode($exception),
            ]]);
        }
    }

    /** The exception's code as Composer's Application exits with it: an HTTP status is no exit code. */
    private static function exitCode(Throwable $exception): int
    {
        if ($exception instanceof \Composer\Downloader\TransportException) {
            return \Composer\Installer::ERROR_TRANSPORT_EXCEPTION;
        }

        return is_numeric($exception->getCode()) ? (int) $exception->getCode() : 0;
    }

    /** @param array<string, mixed> $message */
    private function write(array $message): void
    {
        // JSON_THROW_ON_ERROR needs PHP 7.3, and the bridge supports Composer's PHP 7.2.5 minimum.
        $data = json_encode($message, JSON_UNESCAPED_SLASHES | JSON_PRESERVE_ZERO_FRACTION);
        if ($data === false) {
            throw new RuntimeException('Cannot encode a message for Pico: '.json_last_error_msg());
        }
        $frame = pack('N', strlen($data)).$data;
        for ($written = 0; $written < strlen($frame); $written += $count) {
            $count = fwrite($this->socket, substr($frame, $written));
            if ($count === false || $count === 0) {
                throw new RuntimeException('Cannot write to Pico');
            }
        }
    }

    /** @return array<string, mixed>|null null when Pico closed the connection */
    private function read(): ?array
    {
        $header = $this->readBytes(4);
        if ($header === null) {
            return null;
        }
        $data = $this->readBytes(unpack('N', $header)[1]);
        if ($data === null) {
            throw new RuntimeException('Pico closed the connection mid-message');
        }

        $message = json_decode($data, true, 512);
        if (!is_array($message)) {
            throw new RuntimeException('Pico sent a message that is not a JSON object: '.json_last_error_msg());
        }

        return $message;
    }

    private function readBytes(int $length): ?string
    {
        $buffer = '';
        while (strlen($buffer) < $length) {
            $chunk = fread($this->socket, $length - strlen($buffer));
            if ($chunk === false || $chunk === '') {
                // default_socket_timeout ran out while Pico was busy, and the connection is still open.
                if (stream_get_meta_data($this->socket)['timed_out']) {
                    continue;
                }

                return null;
            }
            $buffer .= $chunk;
        }

        return $buffer;
    }
}
