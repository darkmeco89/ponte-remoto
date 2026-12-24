#define WINVER 0x0A00
#define _WIN32_WINNT 0x0A00
#define UNICODE
#define _UNICODE
#include <windows.h>
#include <initguid.h>
#include <mmdeviceapi.h>
#include <audioclient.h>
#include <oleacc.h>
#include <ks.h>
#include <ksmedia.h>
#include <algorithm>
#include <cmath>
#include <cstdlib>
#include <cstring>
#include <string>
#include <thread>
#include <vector>
#include "native.h"
#include "third_party/openh264/codec_api.h"

// ---------------------------------------------------------------- desktop

int desk_sync(void) {
  static thread_local std::wstring cur;
  HDESK d = OpenInputDesktop(0, FALSE, GENERIC_ALL);
  if (!d) return -1;
  wchar_t name[128] = L"";
  DWORD n = 0;
  GetUserObjectInformationW(d, UOI_NAME, name, sizeof name, &n);
  if (cur == name) { CloseDesktop(d); return 0; }
  HDESK old = GetThreadDesktop(GetCurrentThreadId());
  if (!SetThreadDesktop(d)) { CloseDesktop(d); return -1; }
  if (!cur.empty()) CloseDesktop(old);
  cur = name;
  return 1;
}

static BOOL CALLBACK monCb(HMONITOR m, HDC, LPRECT, LPARAM p) {
  MONITORINFO i = {sizeof i};
  if (GetMonitorInfoW(m, &i))
    ((std::vector<Mon> *)p)->push_back({(int)i.rcMonitor.left, (int)i.rcMonitor.top,
      (int)(i.rcMonitor.right - i.rcMonitor.left), (int)(i.rcMonitor.bottom - i.rcMonitor.top),
      (i.dwFlags & MONITORINFOF_PRIMARY) ? 1 : 0});
  return TRUE;
}

int mon_list(Mon *out, int max) {
  std::vector<Mon> v;
  EnumDisplayMonitors(nullptr, nullptr, monCb, (LPARAM)&v);
  std::sort(v.begin(), v.end(), [](const Mon &a, const Mon &b) {
    if (a.primary != b.primary) return a.primary > b.primary;
    return a.x != b.x ? a.x < b.x : a.y < b.y;
  });
  int n = std::min((int)v.size(), max);
  std::copy_n(v.begin(), n, out);
  return n;
}

// ---------------------------------------------------------------- cattura e video

struct Cap {
  HDC mem = nullptr;
  HBITMAP bmp = nullptr;
  HGDIOBJ old = nullptr;
  uint8_t *bits = nullptr;
  int w = 0, h = 0, ow = 0, oh = 0, hide = 0, kind = 1;
  std::vector<uint8_t> out, prev, yuv, bs;
  ISVCEncoder *enc = nullptr;
  int ew = 0, eh = 0, kbps = 0, fps = 0;
  long long frames = 0;
};

Cap *cap_new(void) { return new Cap(); }

static void encFree(Cap *c) {
  if (c->enc) { c->enc->Uninitialize(); WelsDestroySVCEncoder(c->enc); c->enc = nullptr; }
}
static void dibFree(Cap *c) {
  if (c->mem) { SelectObject(c->mem, c->old); DeleteObject(c->bmp); DeleteDC(c->mem); }
  c->mem = nullptr; c->bmp = nullptr; c->bits = nullptr; c->w = c->h = 0;
}
void cap_free(Cap *c) { encFree(c); dibFree(c); delete c; }
void cap_hide_cursor(Cap *c, int hide) { c->hide = hide; }
int cap_cursor(Cap *c) { return c->kind; }
uint8_t *cap_pixels(Cap *c) { return c->out.data(); }

static int cursorKind(HCURSOR h) {
  static const struct { LPCWSTR id; int k; } T[] = {{IDC_ARROW, 1}, {IDC_IBEAM, 2}, {IDC_HAND, 3}, {IDC_SIZEWE, 4}, {IDC_SIZENS, 5},
    {IDC_SIZENWSE, 6}, {IDC_SIZENESW, 7}, {IDC_SIZEALL, 8}, {IDC_WAIT, 9}, {IDC_CROSS, 10}};
  for (auto &t : T) if (h == LoadCursorW(nullptr, t.id)) return t.k;
  // Alcuni programmi caricano una copia propria del puntatore di sistema: vale il numero di risorsa.
  ICONINFOEXW i = {sizeof i};
  if (GetIconInfoExW(h, &i)) {
    if (i.hbmMask) DeleteObject(i.hbmMask);
    if (i.hbmColor) DeleteObject(i.hbmColor);
    for (auto &t : T) if (i.wResID && i.wResID == LOWORD((ULONG_PTR)t.id)) return t.k;
  }
  return 1;
}

static void drawCursor(Cap *c, HDC dc, int ox, int oy, int w, int h, int *cx, int *cy) {
  CURSORINFO ci = {sizeof ci};
  *cx = *cy = 65535;
  if (!GetCursorInfo(&ci)) return;
  int px = ci.ptScreenPos.x - ox, py = ci.ptScreenPos.y - oy;
  if (px < 0 || py < 0 || px >= w || py >= h) return;
  *cx = (int)((long long)px * 65534 / w);
  *cy = (int)((long long)py * 65534 / h);
  bool vis = (ci.flags & CURSOR_SHOWING) && ci.hCursor;
  c->kind = vis ? cursorKind(ci.hCursor) : 0;
  if (!vis || c->hide) return;
  ICONINFO ii;
  if (!GetIconInfo(ci.hCursor, &ii)) return;
  DrawIconEx(dc, px - (int)ii.xHotspot, py - (int)ii.yHotspot, ci.hCursor, 0, 0, 0, nullptr, DI_NORMAL);
  if (ii.hbmMask) DeleteObject(ii.hbmMask);
  if (ii.hbmColor) DeleteObject(ii.hbmColor);
}

// Riduzione a media d'area, separabile: il testo resta leggibile.
static void scale(const uint8_t *src, int sw, int sh, uint8_t *dst, int dw, int dh) {
  struct Span { int a, n; };
  std::vector<Span> sx(dw);
  std::vector<uint16_t> wx;
  std::vector<int> wo(dw);
  auto weights = [](int i, int s, int d, int &a, std::vector<uint16_t> &w) {
    double lo = (double)i * s / d, hi = (double)(i + 1) * s / d;
    a = (int)lo;
    int b = std::min(s, (int)std::ceil(hi - 1e-9)), sum = 0;
    size_t at = w.size();
    for (int k = a; k < b; k++) {
      double f = std::min(hi, k + 1.0) - std::max(lo, (double)k);
      int v = (int)std::lround(f / (hi - lo) * 256);
      w.push_back((uint16_t)v); sum += v;
    }
    w[at] = (uint16_t)(w[at] + 256 - sum);
    return b - a;
  };
  for (int i = 0; i < dw; i++) { wo[i] = (int)wx.size(); sx[i].n = weights(i, sw, dw, sx[i].a, wx); }
  int nt = std::max(1u, std::min(4u, std::thread::hardware_concurrency() / 2));
  auto band = [&](int y0, int y1) {
    std::vector<uint32_t> acc((size_t)sw * 4);
    std::vector<uint16_t> wy;
    for (int y = y0; y < y1; y++) {
      int a; wy.clear();
      int n = weights(y, sh, dh, a, wy);
      std::fill(acc.begin(), acc.end(), 0);
      for (int k = 0; k < n; k++) {
        const uint8_t *s = src + (size_t)(a + k) * sw * 4;
        uint32_t w = wy[k], *p = acc.data();
        for (int i = 0; i < sw * 4; i++) p[i] += s[i] * w;
      }
      uint8_t *o = dst + (size_t)y * dw * 4;
      for (int x = 0; x < dw; x++, o += 4) {
        uint32_t b = 0, g = 0, r = 0;
        const uint16_t *w = &wx[wo[x]];
        const uint32_t *p = &acc[(size_t)sx[x].a * 4];
        for (int k = 0; k < sx[x].n; k++, p += 4) { b += p[0] * w[k]; g += p[1] * w[k]; r += p[2] * w[k]; }
        o[0] = (uint8_t)std::min(255u, (b + 32768) >> 16);
        o[1] = (uint8_t)std::min(255u, (g + 32768) >> 16);
        o[2] = (uint8_t)std::min(255u, (r + 32768) >> 16);
        o[3] = 255;
      }
    }
  };
  std::vector<std::thread> th;
  for (int i = 1; i < nt; i++) th.emplace_back(band, dh * i / nt, dh * (i + 1) / nt);
  band(0, dh / nt);
  for (auto &t : th) t.join();
}

int cap_grab(Cap *c, int x, int y, int w, int h, int maxw, int maxh, int force, int *ow, int *oh, int *cx, int *cy) {
  if (w <= 0 || h <= 0) return -1;
  HDC scr = GetDC(nullptr);
  if (!scr) return -1;
  if (!c->mem || c->w != w || c->h != h) {
    dibFree(c);
    BITMAPINFO bi = {};
    bi.bmiHeader = {sizeof(BITMAPINFOHEADER), w, -h, 1, 32, BI_RGB};
    void *bits = nullptr;
    c->mem = CreateCompatibleDC(scr);
    c->bmp = CreateDIBSection(scr, &bi, DIB_RGB_COLORS, &bits, nullptr, 0);
    if (!c->mem || !c->bmp) {
      if (c->bmp) DeleteObject(c->bmp);
      if (c->mem) DeleteDC(c->mem);
      c->mem = nullptr; c->bmp = nullptr;
      ReleaseDC(nullptr, scr);
      return -2;
    }
    c->old = SelectObject(c->mem, c->bmp);
    c->bits = (uint8_t *)bits; c->w = w; c->h = h;
  }
  BOOL ok = BitBlt(c->mem, 0, 0, w, h, scr, x, y, SRCCOPY);
  ReleaseDC(nullptr, scr);
  if (!ok) return -3;
  drawCursor(c, c->mem, x, y, w, h, cx, cy);
  GdiFlush();

  double k = std::min(1.0, std::min((double)maxw / w, (double)maxh / h));
  int nw = std::max(16, (int)(w * k)) & ~1, nh = std::max(16, (int)(h * k)) & ~1;
  bool resized = nw != c->ow || nh != c->oh;
  c->ow = nw; c->oh = nh;
  *ow = nw; *oh = nh;
  size_t sz = (size_t)nw * nh * 4;
  c->prev.swap(c->out);
  c->out.resize(sz);
  if (nw == (w & ~1) && nh == (h & ~1)) {
    for (int r = 0; r < nh; r++) memcpy(&c->out[(size_t)r * nw * 4], c->bits + (size_t)r * w * 4, (size_t)nw * 4);
  } else {
    scale(c->bits, w, h, c->out.data(), nw, nh);
  }
  if (force || resized || c->prev.size() != sz) return 1;
  return memcmp(c->prev.data(), c->out.data(), sz) != 0;
}

int cap_bands(Cap *c, int *o, int max) {
  int w = c->ow, n = 0, gap = 99;
  if (!w || c->prev.size() != c->out.size()) return 0;
  const uint32_t *A = (const uint32_t *)c->prev.data(), *B = (const uint32_t *)c->out.data();
  for (int y = 0; y < c->oh; y++) {
    const uint32_t *a = A + (size_t)y * w, *d = B + (size_t)y * w;
    if (!memcmp(a, d, (size_t)w * 4)) { gap++; continue; }
    if (gap > 4) {  // poche righe uguali separano ancora la stessa riga di testo
      if (n == max) return n;
      o[n * 4] = w; o[n * 4 + 1] = y; o[n * 4 + 2] = 0; n++;
    }
    gap = 0;
    int *q = o + (n - 1) * 4;
    for (int x = 0; x < q[0]; x++) if (a[x] != d[x]) { q[0] = x; break; }
    for (int x = w - 1; x >= q[2]; x--) if (a[x] != d[x]) { q[2] = x + 1; break; }
    q[3] = y + 1;
  }
  return n;
}

// BGRA -> I420, BT.709 gamma limitata.
static void yuvBand(const uint8_t *s, int w, int h0, int h1, uint8_t *Y, uint8_t *U, uint8_t *V) {
  for (int y = h0; y < h1; y++) {
    const uint8_t *p = s + (size_t)y * w * 4;
    uint8_t *o = Y + (size_t)y * w;
    for (int x = 0; x < w; x++) o[x] = (uint8_t)((p[x*4+2] * 47 + p[x*4+1] * 157 + p[x*4] * 16 + 4224) >> 8);
  }
  for (int y = h0 / 2; y < h1 / 2; y++) {
    const uint8_t *a = s + (size_t)y * 2 * w * 4, *b = a + (size_t)w * 4;
    uint8_t *u = U + (size_t)y * (w / 2), *v = V + (size_t)y * (w / 2);
    for (int x = 0; x < w / 2; x++) {
      int B = a[x*8] + a[x*8+4] + b[x*8] + b[x*8+4];
      int G = a[x*8+1] + a[x*8+5] + b[x*8+1] + b[x*8+5];
      int R = a[x*8+2] + a[x*8+6] + b[x*8+2] + b[x*8+6];
      u[x] = (uint8_t)((-26 * R - 86 * G + 112 * B + 131584) >> 10);
      v[x] = (uint8_t)((112 * R - 102 * G - 10 * B + 131584) >> 10);
    }
  }
}

static void toYuv(const uint8_t *s, int w, int h, uint8_t *Y, uint8_t *U, uint8_t *V) {
  int nt = (int)std::max(1u, std::min(4u, std::thread::hardware_concurrency() / 2));
  std::vector<std::thread> th;
  auto cut = [&](int i) { return (h * i / nt) & ~1; };
  for (int i = 1; i < nt; i++) th.emplace_back(yuvBand, s, w, cut(i), i == nt - 1 ? h : cut(i + 1), Y, U, V);
  yuvBand(s, w, 0, nt == 1 ? h : cut(1), Y, U, V);
  for (auto &t : th) t.join();
}

static int encOpen(Cap *c, int kbps, int fps) {
  encFree(c);
  if (WelsCreateSVCEncoder(&c->enc) || !c->enc) return -1;
  int level = WELS_LOG_QUIET;
  c->enc->SetOption(ENCODER_OPTION_TRACE_LEVEL, &level);
  SEncParamExt p;
  c->enc->GetDefaultParams(&p);
  p.iUsageType = SCREEN_CONTENT_REAL_TIME;
  p.iPicWidth = c->ow; p.iPicHeight = c->oh;
  p.iTargetBitrate = kbps * 1000; p.iMaxBitrate = UNSPECIFIED_BIT_RATE;
  p.iRCMode = RC_BITRATE_MODE;
  p.fMaxFrameRate = (float)fps;
  p.iComplexityMode = LOW_COMPLEXITY;
  p.uiIntraPeriod = 0;
  p.eSpsPpsIdStrategy = CONSTANT_ID;
  p.bEnableFrameSkip = false;
  p.bEnableLongTermReference = false;
  p.iNumRefFrame = 1;
  p.iMinQp = 12; p.iMaxQp = 42;
  int cores = (int)std::thread::hardware_concurrency();
  int nt = std::max(1, std::min(4, cores / 2));
  p.iMultipleThreadIdc = (unsigned short)nt;
  auto &l = p.sSpatialLayers[0];
  l.uiProfileIdc = PRO_BASELINE;
  l.iVideoWidth = c->ow; l.iVideoHeight = c->oh;
  l.fFrameRate = (float)fps;
  l.iSpatialBitrate = p.iTargetBitrate; l.iMaxSpatialBitrate = UNSPECIFIED_BIT_RATE;
  l.sSliceArgument.uiSliceMode = nt > 1 ? SM_FIXEDSLCNUM_SLICE : SM_SINGLE_SLICE;
  l.sSliceArgument.uiSliceNum = nt;
  l.bVideoSignalTypePresent = true; l.uiVideoFormat = VF_UNDEF; l.bFullRange = false;
  l.bColorDescriptionPresent = true;
  l.uiColorPrimaries = CP_BT709; l.uiTransferCharacteristics = TRC_BT709; l.uiColorMatrix = CM_BT709;
  if (c->enc->InitializeExt(&p)) { WelsDestroySVCEncoder(c->enc); c->enc = nullptr; return -2; }
  int fmt = videoFormatI420;
  c->enc->SetOption(ENCODER_OPTION_DATAFORMAT, &fmt);
  c->ew = c->ow; c->eh = c->oh; c->kbps = kbps; c->fps = fps; c->frames = 0;
  return 0;
}

int cap_encode(Cap *c, int kbps, int fps, int key, uint8_t **data, int *isKey) {
  if (!c->enc || c->ew != c->ow || c->eh != c->oh || c->fps != fps) {
    if (encOpen(c, kbps, fps)) return -1;
    key = 1;
  }
  if (kbps != c->kbps) {
    SBitrateInfo b; b.iLayer = SPATIAL_LAYER_ALL; b.iBitrate = kbps * 1000;
    c->enc->SetOption(ENCODER_OPTION_BITRATE, &b);
    c->kbps = kbps;
  }
  int w = c->ow, h = c->oh;
  c->yuv.resize((size_t)w * h * 3 / 2);
  uint8_t *Y = c->yuv.data(), *U = Y + (size_t)w * h, *V = U + (size_t)w * h / 4;
  toYuv(c->out.data(), w, h, Y, U, V);
  if (key) c->enc->ForceIntraFrame(true);
  SSourcePicture s = {};
  s.iColorFormat = videoFormatI420;
  s.iPicWidth = w; s.iPicHeight = h;
  s.iStride[0] = w; s.iStride[1] = s.iStride[2] = w / 2;
  s.pData[0] = Y; s.pData[1] = U; s.pData[2] = V;
  s.uiTimeStamp = c->frames++ * 1000 / fps;
  SFrameBSInfo i = {};
  if (c->enc->EncodeFrame(&s, &i)) return -2;
  c->bs.clear();
  if (i.eFrameType != videoFrameTypeSkip) {
    for (int l = 0; l < i.iLayerNum; l++) {
      int n = 0;
      for (int k = 0; k < i.sLayerInfo[l].iNalCount; k++) n += i.sLayerInfo[l].pNalLengthInByte[k];
      c->bs.insert(c->bs.end(), i.sLayerInfo[l].pBsBuf, i.sLayerInfo[l].pBsBuf + n);
    }
  }
  *isKey = i.eFrameType == videoFrameTypeIDR;
  *data = c->bs.data();
  return (int)c->bs.size();
}

// ---------------------------------------------------------------- input

static void sendMouse(DWORD flags, int dx, int dy, DWORD data) {
  INPUT i = {}; i.type = INPUT_MOUSE;
  i.mi.dx = dx; i.mi.dy = dy; i.mi.dwFlags = flags; i.mi.mouseData = data;
  SendInput(1, &i, sizeof i);
}

void in_move(int x, int y) {
  int vx = GetSystemMetrics(SM_XVIRTUALSCREEN), vy = GetSystemMetrics(SM_YVIRTUALSCREEN);
  int vw = std::max(2, GetSystemMetrics(SM_CXVIRTUALSCREEN)), vh = std::max(2, GetSystemMetrics(SM_CYVIRTUALSCREEN));
  // Arrotondato al centro del pixel, altrimenti Windows sbaglia di un punto.
  int ax = (int)(((long long)(x - vx) * 65536 + 32768) / vw), ay = (int)(((long long)(y - vy) * 65536 + 32768) / vh);
  sendMouse(MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK, ax, ay, 0);
}

void in_rel(int dx, int dy, int l, int t, int r, int b) {
  POINT p;
  if (!GetCursorPos(&p)) return;
  in_move(std::clamp((int)p.x + dx, l, r - 1), std::clamp((int)p.y + dy, t, b - 1));
}

void in_button(int btn, int down) {
  static const DWORD f[3][2] = {{MOUSEEVENTF_LEFTUP, MOUSEEVENTF_LEFTDOWN}, {MOUSEEVENTF_RIGHTUP, MOUSEEVENTF_RIGHTDOWN},
                                {MOUSEEVENTF_MIDDLEUP, MOUSEEVENTF_MIDDLEDOWN}};
  if (btn < 0 || btn > 2) return;
  if (GetSystemMetrics(SM_SWAPBUTTON) && btn < 2) btn ^= 1;
  sendMouse(f[btn][down ? 1 : 0], 0, 0, 0);
}

void in_wheel(int dx, int dy) {
  if (dy) sendMouse(MOUSEEVENTF_WHEEL, 0, 0, (DWORD)dy);
  if (dx) sendMouse(MOUSEEVENTF_HWHEEL, 0, 0, (DWORD)dx);
}

void in_vk(int vk, int down) {
  INPUT i = {}; i.type = INPUT_KEYBOARD;
  i.ki.wVk = (WORD)vk;
  i.ki.wScan = (WORD)MapVirtualKeyW(vk, MAPVK_VK_TO_VSC);
  switch (vk) {
    case VK_LEFT: case VK_RIGHT: case VK_UP: case VK_DOWN: case VK_HOME: case VK_END: case VK_PRIOR: case VK_NEXT:
    case VK_INSERT: case VK_DELETE: case VK_LWIN: case VK_RWIN: case VK_APPS: case VK_RCONTROL: case VK_RMENU:
    case VK_DIVIDE: case VK_NUMLOCK: case VK_SNAPSHOT:
    case VK_VOLUME_MUTE: case VK_VOLUME_DOWN: case VK_VOLUME_UP:
    case VK_MEDIA_NEXT_TRACK: case VK_MEDIA_PREV_TRACK: case VK_MEDIA_PLAY_PAUSE:
      i.ki.dwFlags |= KEYEVENTF_EXTENDEDKEY;
  }
  if (!down) i.ki.dwFlags |= KEYEVENTF_KEYUP;
  SendInput(1, &i, sizeof i);
}

int in_char_vk(int ch) { return VkKeyScanW((wchar_t)ch); }

void in_unicode(int ch) {
  INPUT i[2] = {};
  for (int k = 0; k < 2; k++) {
    i[k].type = INPUT_KEYBOARD;
    i[k].ki.wScan = (WORD)ch;
    i[k].ki.dwFlags = KEYEVENTF_UNICODE | (k ? KEYEVENTF_KEYUP : 0);
  }
  SendInput(2, i, sizeof(INPUT));
}

// ---------------------------------------------------------------- cursore di scrittura

int caret_get(int *x, int *y, int *h) {
  static thread_local bool com = SUCCEEDED(CoInitializeEx(nullptr, COINIT_MULTITHREADED));
  (void)com;
  GUITHREADINFO g = {sizeof g};
  if (!GetGUIThreadInfo(0, &g)) return 0;
  if (g.hwndCaret && g.rcCaret.bottom > g.rcCaret.top) {
    // I programmi non consapevoli dei DPI danno misure "logiche": si riportano ai pixel veri.
    double k = 1;
    static auto wnd = (UINT(WINAPI *)(HWND))(void *)GetProcAddress(GetModuleHandleW(L"user32.dll"), "GetDpiForWindow");
    static auto mon = (HRESULT(WINAPI *)(HMONITOR, int, UINT *, UINT *))(void *)GetProcAddress(LoadLibraryExW(L"shcore.dll", nullptr, LOAD_LIBRARY_SEARCH_SYSTEM32), "GetDpiForMonitor");
    UINT dx = 0, dy = 0, dw = wnd ? wnd(g.hwndCaret) : 0;
    if (dw && mon && SUCCEEDED(mon(MonitorFromWindow(g.hwndCaret, MONITOR_DEFAULTTONEAREST), 0, &dx, &dy)) && dy) k = (double)dy / dw;
    POINT o = {0, 0};
    if (ClientToScreen(g.hwndCaret, &o)) {
      *x = o.x + (int)(g.rcCaret.left * k); *y = o.y + (int)(g.rcCaret.top * k);
      *h = std::max(1, (int)((g.rcCaret.bottom - g.rcCaret.top) * k));
      return 1;
    }
  }
  HWND f = g.hwndFocus ? g.hwndFocus : g.hwndActive;
  if (!f || IsHungAppWindow(f)) return 0;
  IAccessible *a = nullptr;
  if (FAILED(AccessibleObjectFromWindow(f, (DWORD)OBJID_CARET, __uuidof(IAccessible), (void **)&a)) || !a) return 0;
  VARIANT self; VariantInit(&self); self.vt = VT_I4; self.lVal = CHILDID_SELF;
  long l = 0, t = 0, w = 0, hh = 0;
  HRESULT hr = a->accLocation(&l, &t, &w, &hh, self);
  a->Release();
  if (FAILED(hr) || hh <= 0 || (l == 0 && t == 0)) return 0;
  *x = (int)l; *y = (int)t; *h = (int)hh;
  return 2;
}

// ---------------------------------------------------------------- appunti

static bool clipOpen() {
  for (int i = 0; i < 10; i++) { if (OpenClipboard(nullptr)) return true; Sleep(15); }
  return false;
}

int clip_get(char **out) {
  *out = nullptr;
  if (!IsClipboardFormatAvailable(CF_UNICODETEXT) || !clipOpen()) return -1;
  int n = -1;
  if (HANDLE h = GetClipboardData(CF_UNICODETEXT)) {
    if (auto *w = (const wchar_t *)GlobalLock(h)) {
      int len = (int)wcsnlen(w, GlobalSize(h) / 2);
      n = len ? WideCharToMultiByte(CP_UTF8, 0, w, len, nullptr, 0, nullptr, nullptr) : 0;
      *out = (char *)malloc(n + 1);
      if (n) WideCharToMultiByte(CP_UTF8, 0, w, len, *out, n, nullptr, nullptr);
      (*out)[n] = 0;
      GlobalUnlock(h);
    }
  }
  CloseClipboard();
  return n;
}

int clip_set(const char *s) {
  int n = MultiByteToWideChar(CP_UTF8, 0, s, -1, nullptr, 0);
  HGLOBAL h = GlobalAlloc(GMEM_MOVEABLE, (size_t)n * 2);
  if (!h) return -1;
  MultiByteToWideChar(CP_UTF8, 0, s, -1, (wchar_t *)GlobalLock(h), n);
  GlobalUnlock(h);
  if (!clipOpen()) { GlobalFree(h); return -1; }
  EmptyClipboard();
  bool ok = SetClipboardData(CF_UNICODETEXT, h) != nullptr;
  CloseClipboard();
  if (!ok) GlobalFree(h);
  return ok ? 0 : -1;
}

uint32_t clip_seq(void) { return GetClipboardSequenceNumber(); }

// ---------------------------------------------------------------- audio (WASAPI loopback)

struct Aud {
  IMMDeviceEnumerator *en = nullptr;
  IMMDevice *dev = nullptr;
  IAudioClient *cl = nullptr;
  IAudioCaptureClient *cap = nullptr;
  WAVEFORMATEX *fmt = nullptr;
  bool flt = false, com = false;
  double pos = 0, acc = 0; int cnt = 0;
  std::vector<int16_t> q;
};

void aud_close(Aud *a) {
  if (!a) return;
  if (a->cl) a->cl->Stop();
  if (a->cap) a->cap->Release();
  if (a->cl) a->cl->Release();
  if (a->dev) a->dev->Release();
  if (a->en) a->en->Release();
  if (a->fmt) CoTaskMemFree(a->fmt);
  if (a->com) CoUninitialize();
  delete a;
}

Aud *aud_open(void) {
  Aud *a = new Aud();
  a->com = SUCCEEDED(CoInitializeEx(nullptr, COINIT_MULTITHREADED));
  bool ok = SUCCEEDED(CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL, __uuidof(IMMDeviceEnumerator), (void **)&a->en)) &&
    SUCCEEDED(a->en->GetDefaultAudioEndpoint(eRender, eConsole, &a->dev)) &&
    SUCCEEDED(a->dev->Activate(__uuidof(IAudioClient), CLSCTX_ALL, nullptr, (void **)&a->cl)) &&
    SUCCEEDED(a->cl->GetMixFormat(&a->fmt)) &&
    SUCCEEDED(a->cl->Initialize(AUDCLNT_SHAREMODE_SHARED, AUDCLNT_STREAMFLAGS_LOOPBACK, 2000000, 0, a->fmt, nullptr)) &&
    SUCCEEDED(a->cl->GetService(__uuidof(IAudioCaptureClient), (void **)&a->cap)) && SUCCEEDED(a->cl->Start());
  if (ok) {
    a->flt = a->fmt->wFormatTag == WAVE_FORMAT_IEEE_FLOAT ||
      (a->fmt->wFormatTag == WAVE_FORMAT_EXTENSIBLE && ((WAVEFORMATEXTENSIBLE *)a->fmt)->SubFormat.Data1 == WAVE_FORMAT_IEEE_FLOAT);
    ok = (a->flt && a->fmt->wBitsPerSample == 32) || (!a->flt && a->fmt->wBitsPerSample == 16);
  }
  if (!ok) { aud_close(a); return nullptr; }
  return a;
}

int aud_read(Aud *a, int16_t *out, int max) {
  UINT32 n = 0;
  HRESULT hr;
  while (SUCCEEDED(hr = a->cap->GetNextPacketSize(&n)) && n) {
    BYTE *d; UINT32 fr; DWORD fl;
    if (FAILED(hr = a->cap->GetBuffer(&d, &fr, &fl, nullptr, nullptr))) break;
    int ch = a->fmt->nChannels;
    double step = 24000.0 / a->fmt->nSamplesPerSec;
    for (UINT32 i = 0; i < fr; i++) {
      double v = 0;
      if (!(fl & AUDCLNT_BUFFERFLAGS_SILENT))
        for (int k = 0; k < std::min(ch, 2); k++)
          v += a->flt ? ((float *)d)[i * ch + k] : ((int16_t *)d)[i * ch + k] / 32768.0;
      a->acc += v / std::min(ch, 2); a->cnt++;
      a->pos += step;
      if (a->pos >= 1) {
        a->pos -= 1;
        a->q.push_back((int16_t)std::clamp(a->acc / a->cnt * 32767, -32768.0, 32767.0));
        a->acc = 0; a->cnt = 0;
      }
    }
    a->cap->ReleaseBuffer(fr);
  }
  if (FAILED(hr)) return -1;  // dispositivo cambiato: chi chiama riapre
  int m = std::min(max, (int)a->q.size());
  std::copy_n(a->q.begin(), m, out);
  a->q.erase(a->q.begin(), a->q.begin() + m);
  return m;
}

// ---------------------------------------------------------------- varie

void awake(int sys, int disp) {
  SetThreadExecutionState(ES_CONTINUOUS | (sys ? ES_SYSTEM_REQUIRED : 0) | (disp ? ES_DISPLAY_REQUIRED : 0));
}
int lock_pc(void) { return LockWorkStation() ? 0 : -1; }

int send_sas(void) {
  static auto fn = (void(WINAPI *)(BOOL))(void *)GetProcAddress(LoadLibraryExW(L"sas.dll", nullptr, LOAD_LIBRARY_SEARCH_SYSTEM32), "SendSAS");
  if (!fn) return -1;
  fn(FALSE);
  return 0;
}
