"""Raw Python SIP stack — no Asterisk, no external SIP library.
Only Python stdlib (socket, hashlib, threading, wave, struct).
Modules:
  sip_message — parse/build SIP messages, digest auth
  rtp         — RTP, G.711 u-law, RFC2833 DTMF, WAV playback
  callback_server — B2BUA: reject -> callback -> IVR (number+#) -> bridge
"""
