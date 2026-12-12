#!/usr/bin/env python3
"""An independent implementation of draw.Committee (consensus/zbft/draw) in plain Python: its own Keccak-256, its own
sampling. The fixtures of TestCommitteeFixtures were checked against it, not only against the Go code.
usage: python3 -I crosscheck.py            (prints the fixtures)"""
import struct

RC = [0x0000000000000001, 0x0000000000008082, 0x800000000000808A, 0x8000000080008000, 0x000000000000808B, 0x0000000080000001,
      0x8000000080008081, 0x8000000000008009, 0x000000000000008A, 0x0000000000000088, 0x0000000080008009, 0x000000008000000A,
      0x000000008000808B, 0x800000000000008B, 0x8000000000008089, 0x8000000000008003, 0x8000000000008002, 0x8000000000000080,
      0x000000000000800A, 0x800000008000000A, 0x8000000080008081, 0x8000000000008080, 0x0000000080000001, 0x8000000080008008]
ROT = [[0, 36, 3, 41, 18], [1, 44, 10, 45, 2], [62, 6, 43, 15, 61], [28, 55, 25, 21, 56], [27, 20, 39, 8, 14]]
M = (1 << 64) - 1


def rol(x, n):
    n %= 64
    return ((x << n) | (x >> (64 - n))) & M if n else x


def keccak_f(a):
    for rnd in range(24):
        c = [a[x][0] ^ a[x][1] ^ a[x][2] ^ a[x][3] ^ a[x][4] for x in range(5)]
        d = [c[(x - 1) % 5] ^ rol(c[(x + 1) % 5], 1) for x in range(5)]
        a = [[a[x][y] ^ d[x] for y in range(5)] for x in range(5)]
        b = [[0] * 5 for _ in range(5)]
        for x in range(5):
            for y in range(5):
                b[y][(2 * x + 3 * y) % 5] = rol(a[x][y], ROT[x][y])
        a = [[b[x][y] ^ ((~b[(x + 1) % 5][y]) & b[(x + 2) % 5][y]) for y in range(5)] for x in range(5)]
        a[0][0] ^= RC[rnd]
    return a


def keccak256(data: bytes) -> bytes:
    rate = 136
    msg = bytearray(data)
    msg.append(0x01)
    while len(msg) % rate:
        msg.append(0)
    msg[-1] |= 0x80
    a = [[0] * 5 for _ in range(5)]
    for off in range(0, len(msg), rate):
        for i in range(rate // 8):
            x, y = i % 5, i // 5
            a[x][y] ^= struct.unpack('<Q', msg[off + 8 * i: off + 8 * i + 8])[0]
        a = keccak_f(a)
    out = b''
    for i in range(4):
        x, y = i % 5, i // 5
        out += struct.pack('<Q', a[x][y])
    return out


assert keccak256(b'').hex() == 'c5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470'
assert keccak256(b'abc').hex() == '4e03657aea45a94fc7d47ba826c8d667c0d1e6e33a64a036ec44f58fa12d6c45'
# two blocks of the sponge (200 bytes, the rate is 136)
assert keccak256(bytes(range(200))).hex() == 'bfb0aa97863e797943cf7c33bb7e880bb4543f3d2703c0923c6901c2af57b890'


class Stream:
    def __init__(self, seed):
        self.seed, self.ctr, self.buf, self.pos = seed, 0, b'', 32

    def next64(self):
        if self.pos + 8 > 32:
            self.buf = keccak256(b'zbft/draw/1' + self.seed + struct.pack('>Q', self.ctr))
            self.ctr += 1
            self.pos = 0
        v = struct.unpack('>Q', self.buf[self.pos:self.pos + 8])[0]
        self.pos += 8
        return v

    def below(self, n):
        threshold = ((1 << 64) - n) % n
        while True:
            x = self.next64()
            if x >= threshold:
                return x % n


def committee(seed, keys, m):
    keys = sorted(keys)
    if m >= len(keys):
        return keys
    idx = list(range(len(keys)))
    s = Stream(seed)
    for i in range(m):
        j = i + s.below(len(idx) - i)
        idx[i], idx[j] = idx[j], idx[i]
    return [keys[i] for i in sorted(idx[:m])]


def seed_of(i):
    return keccak256(struct.pack('>Q', i) + b'\0' * 24)


if __name__ == '__main__':
    keys = [b'key-%05d' % i for i in range(100)]
    for seed, m in ((0, 5), (1, 5), (42, 7)):
        print(seed, m, ' '.join(k.decode() for k in committee(seed_of(seed), keys, m)))
    # the words of the stream at the counters 0, 1, 255, 256 and 65536 for the seed 0 (pinnedWords in draw_test.go)
    s = Stream(seed_of(0))
    for i in range(262145):
        w = s.next64()
        if i in (0, 1, 4, 1020, 1024, 262144):
            print('word', i, hex(w))
    # 1,200 members of 2,000 keys (more than 255 hashes of the stream): the keccak of the keys joined
    big = committee(seed_of(5), [b'key-%05d' % i for i in range(2000)], 1200)
    print('large', keccak256(b''.join(big)).hex())
