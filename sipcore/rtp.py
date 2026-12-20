"""RTP + G.711 u-law + RFC2833 DTMF + WAV playback. Pure stdlib.
Audio: 8kHz, 20ms frames = 160 PCM samples = 160 u-law bytes, PT 0 (PCMU).
DTMF: PT 101 telephone-event, RFC2833.
"""
import math, random, socket, struct, threading, time, wave

# --- u-law (G.711, Sun linear2ulaw / ulaw2linear, verified) ---
_ULAW_BIAS = 0x84
_ULAW_CLIP = 32635
_SEG_END = (0xFF, 0x1FF, 0x3FF, 0x7FF, 0xFFF, 0x1FFF, 0x3FFF, 0x7FFF)

def _linear_to_ulaw(pcm_val):
    if pcm_val < 0:
        pcm_val = -pcm_val
        mask = 0x7F
    else:
        mask = 0xFF
    if pcm_val > _ULAW_CLIP:
        pcm_val = _ULAW_CLIP
    pcm_val += _ULAW_BIAS
    seg = 8
    for i, end in enumerate(_SEG_END):
        if pcm_val <= end:
            seg = i
            break
    if seg >= 8:
        return 0x7F ^ mask
    uval = (seg << 4) | ((pcm_val >> (seg + 3)) & 0x0F)
    return (uval ^ mask) & 0xFF

def _ulaw_to_linear(u_val):
    u_val = ~u_val & 0xFF
    t = ((u_val & 0x0F) << 3) + _ULAW_BIAS
    t <<= (u_val & 0x70) >> 4
    return (_ULAW_BIAS - t) if (u_val & 0x80) else (t - _ULAW_BIAS)

def pcm16_to_ulaw(pcm_bytes):
    n = len(pcm_bytes) // 2
    out = bytearray(n)
    for i in range(n):
        s = struct.unpack_from("<h", pcm_bytes, i * 2)[0]
        out[i] = _linear_to_ulaw(s)
    return bytes(out)

def ulaw_to_pcm16(ulaw_bytes):
    out = bytearray()
    for b in ulaw_bytes:
        out += struct.pack("<h", _ulaw_to_linear(b))
    return bytes(out)

def load_wav_ulaw(path):
    """Load 8kHz mono WAV -> list of 20ms u-law frames (160 bytes each)."""
    with wave.open(path, "rb") as w:
        assert w.getframerate() == 8000, f"{path}: need 8000 Hz, got {w.getframerate()}"
        assert w.getnchannels() == 1, f"{path}: need mono"
        frames = w.readframes(w.getnframes())
        if w.getsampwidth() == 2:
            pcm = frames
        else:  # 8-bit unsigned
            pcm = b"".join(struct.pack("<h", (b - 128) * 256) for b in frames)
    ulaw = pcm16_to_ulaw(pcm)
    frames = [ulaw[i:i + 160] for i in range(0, len(ulaw), 160)]
    if frames and len(frames[-1]) < 160:
        frames[-1] = frames[-1].ljust(160, b"\x7f")  # silence-pad last frame
    return frames

class RtpSession:
    """One RTP leg: sends u-law audio + DTMF, receives audio + RFC2833 digits."""
    def __init__(self, local_ip, port, remote_ip, remote_port):
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.sock.bind((local_ip, port))
        self.sock.settimeout(0.2)
        self.remote = (remote_ip, remote_port)
        self.ssrc = random.getrandbits(32)
        self.seq = random.randint(0, 65000)
        self.ts = random.randint(0, 2 ** 31)
        self.port = port
        self.running = False
        self.digits = []          # collected DTMF digits (str)
        self.on_digit = None      # callback(digit)
        self.on_audio = None      # callback(ulaw_bytes) — for bridging
        self._last_event = None
        self.rx_packets = 0       # audio packets received (media proof)
        self.tx_packets = 0       # audio packets sent

    def _packet(self, payload, pt=0, marker=False):
        self.seq = (self.seq + 1) & 0xFFFF
        # byte0: V=2,P=0,X=0,CC=0 -> 0x80 ; byte1: M + PT
        hdr = struct.pack(">BBHII", 0x80, ((0x80 if marker else 0) | pt), self.seq, self.ts, self.ssrc)
        return hdr + payload

    def send_audio_frame(self, ulaw160):
        self.sock.sendto(self._packet(ulaw160, pt=0, marker=False), self.remote)
        self.tx_packets += 1
        self.ts = (self.ts + 160) & 0xFFFFFFFF

    def send_dtmf(self, digit):
        """Send one RFC2833 digit (event 0-9,*,#)."""
        events = {"0": 0, "1": 1, "2": 2, "3": 3, "4": 4, "5": 5, "6": 6, "7": 7,
                  "8": 8, "9": 9, "*": 10, "#": 11}
        ev = events.get(digit)
        if ev is None:
            return
        for end, dur in ((0, 160), (0, 320), (1, 480)):
            payload = struct.pack(">BBH", ev, (0x80 if end else 0), dur)
            self.sock.sendto(self._packet(payload, pt=101, marker=(end == 0 and dur == 160)), self.remote)
            time.sleep(0.02)

    def play_wav(self, frames, stop_event=None):
        for i, fr in enumerate(frames):
            if stop_event and stop_event.is_set():
                break
            self.send_audio_frame(fr.ljust(160, b"\x7f"))
            time.sleep(0.02)

    def _handle_packet(self, data):
        if len(data) < 12:
            return
        pt = data[1] & 0x7F
        payload = data[12:]
        if pt == 101 and len(payload) >= 4:  # RFC2833
            ev, end = payload[0], payload[1] & 0x80
            digit = "0123456789*#"[ev] if ev <= 11 else None
            if digit and end and self._last_event != (ev, payload[2:4]):
                self._last_event = (ev, payload[2:4])
                self.digits.append(digit)
                if self.on_digit:
                    self.on_digit(digit)
        elif pt == 0:
            self.rx_packets += 1
            if self.on_audio:
                self.on_audio(payload)

    def recv_loop(self):
        self.running = True
        while self.running:
            try:
                data, _ = self.sock.recvfrom(2048)
                self._handle_packet(data)
            except socket.timeout:
                continue
            except OSError:
                break

    def start(self):
        threading.Thread(target=self.recv_loop, daemon=True).start()

    def stop(self):
        self.running = False
        try:
            self.sock.close()
        except OSError:
            pass
