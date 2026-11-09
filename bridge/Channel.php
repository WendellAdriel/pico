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
    private int $nextId = 0;

    /** @var array<string, callable(mixed, Channel): mixed> */
    private array $methods = [];

    /** @param resource $socket */
    public function __construct(private $socket)
    {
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

    /** Answers Pico's calls until Pico closes the connection. */
    public function serve(): void
    {
        while (($message = $this->read()) !== null) {
            if ($message['type'] !== 'call') {
                throw new RuntimeException("Unexpected {$message['type']} message outside a call");
            }
            $this->answer($message);
        }
    }

    /** Calls a Go handler and returns its result. A Go error is thrown as a GoError. */
    public function call(string $method, mixed $params = null): mixed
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
                throw new GoError($message['error']['message']);
            }

            return $message['result'] ?? null;
        }

        throw new RuntimeException('Pico closed the connection during a call');
    }

    /** @param array{id: int, method: string, params?: mixed} $call */
    private function answer(array $call): void
    {
        $method = $this->methods[$call['method']] ?? null;
        try {
            if ($method === null) {
                throw new RuntimeException("Unknown bridge method {$call['method']}");
            }
            $result = $method($call['params'] ?? null, $this);
            $this->write(['id' => $call['id'], 'type' => 'result', 'result' => $result]);
        } catch (Throwable $exception) {
            $this->write(['id' => $call['id'], 'type' => 'error', 'error' => [
                'class' => $exception::class,
                'message' => $exception->getMessage(),
            ]]);
        }
    }

    /** @param array<string, mixed> $message */
    private function write(array $message): void
    {
        $data = json_encode($message, JSON_THROW_ON_ERROR | JSON_UNESCAPED_SLASHES | JSON_PRESERVE_ZERO_FRACTION);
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

        return json_decode($data, true, 512, JSON_THROW_ON_ERROR);
    }

    private function readBytes(int $length): ?string
    {
        $buffer = '';
        while (strlen($buffer) < $length) {
            $chunk = fread($this->socket, $length - strlen($buffer));
            if ($chunk === false || $chunk === '') {
                return null;
            }
            $buffer .= $chunk;
        }

        return $buffer;
    }
}
