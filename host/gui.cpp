#define WINVER 0x0A00
#define _WIN32_WINNT 0x0A00
#define UNICODE
#define _UNICODE
#include <windows.h>
#include <windowsx.h>
#include <shellapi.h>
#include <objidl.h>
#include <algorithm>
using std::max;
using std::min;
#include <gdiplus.h>
#include <mutex>
#include <string>
#include <vector>
#include "native.h"
using namespace Gdiplus;

extern "C" void goCommand(int);

enum { C_NEWPASS = 1, C_ENABLE, C_AWAKE, C_SERVICE, C_AUTOSTART, C_KICK, C_CONFIRM, C_ACCEPT, C_REJECT,
       L_SHOW = 100, L_COPYID, L_COPYPW, L_OPEN, L_QUIT };
enum { WM_STATE = WM_APP + 1, WM_TRAY, WM_ERR, WM_BYE };

static const Color INK(255, 11, 32, 38), DECK(255, 18, 47, 55), RAIL(255, 34, 72, 82), FOG(255, 158, 183, 188),
                   PAPER(255, 238, 245, 245), LAMP(255, 244, 178, 62), RED(255, 232, 104, 84), GREEN(255, 104, 205, 160);
static const int W = 400, H = 654;

struct Btn { RectF r; int id; };
static HWND wnd, bar;
static HINSTANCE inst;
static UINT dpi = 96, tbMsg;
static GuiState st;
static std::mutex mx;
static bool showPw, quitting;
static int focusIx = -1, copied, hoverId;
static std::vector<Btn> btns, barBtns;
static HICON ico;

static std::wstring wide(const char *s) {
  int n = MultiByteToWideChar(CP_UTF8, 0, s, -1, nullptr, 0);
  std::wstring w(n ? n : 1, 0);
  MultiByteToWideChar(CP_UTF8, 0, s, -1, &w[0], n);
  w.resize(wcslen(w.c_str()));
  return w;
}

static void rounded(GraphicsPath &p, RectF r, float d) {
  d = min(d, min(r.Width, r.Height));
  p.AddArc(r.X, r.Y, d, d, 180, 90);
  p.AddArc(r.GetRight() - d, r.Y, d, d, 270, 90);
  p.AddArc(r.GetRight() - d, r.GetBottom() - d, d, d, 0, 90);
  p.AddArc(r.X, r.GetBottom() - d, d, d, 90, 90);
  p.CloseFigure();
}
static void box(Graphics &g, RectF r, Color c, float d = 20) {
  GraphicsPath p; rounded(p, r, d); SolidBrush b(c); g.FillPath(&b, &p);
}
static void text(Graphics &g, const std::wstring &s, RectF r, float px, Color c, bool bold = false, int align = 0,
                 const wchar_t *face = L"Segoe UI", bool wrap = false) {
  FontFamily ff(face), fb(L"Segoe UI"), fc(L"Tahoma");
  const FontFamily *f = ff.IsAvailable() ? &ff : fb.IsAvailable() ? &fb : fc.IsAvailable() ? &fc : FontFamily::GenericSansSerif();
  Font font(f, px, bold ? FontStyleBold : FontStyleRegular, UnitPixel);
  StringFormat sf(StringFormat::GenericTypographic());
  sf.SetFormatFlags((wrap ? 0 : StringFormatFlagsNoWrap));
  sf.SetTrimming(StringTrimmingEllipsisCharacter);
  sf.SetAlignment(align == 1 ? StringAlignmentCenter : align == 2 ? StringAlignmentFar : StringAlignmentNear);
  sf.SetLineAlignment(wrap ? StringAlignmentNear : StringAlignmentCenter);
  SolidBrush b(c);
  g.DrawString(s.c_str(), -1, &font, r, &sf, &b);
}

// Il segno: un ponte ad arco con le funi, disegnato in un quadrato 32x32.
static void bridge(Graphics &g, float x, float y, float s, Color c) {
  Pen p(c, 2.6f * s / 32), t(c, 1.5f * s / 32);
  p.SetStartCap(LineCapRound); p.SetEndCap(LineCapRound);
  float k = s / 32;
  g.DrawArc(&p, x + 4 * k, y + 7 * k, 24 * k, 30 * k, 180, 180);
  g.DrawLine(&p, x + 1.5f * k, y + 23 * k, x + 30.5f * k, y + 23 * k);
  for (int i = 0; i < 3; i++) {
    float cx = 10 + i * 6.0f, top = i == 1 ? 8.0f : 10.0f;
    g.DrawLine(&t, x + cx * k, y + top * k, x + cx * k, y + 22 * k);
  }
}

static void button(Graphics &g, std::vector<Btn> &v, RectF r, int id, const wchar_t *label, bool strong = false) {
  bool hov = hoverId == id;
  box(g, r, strong ? (hov ? Color(255, 255, 196, 92) : LAMP) : (hov ? Color(255, 46, 90, 101) : RAIL), 14);
  text(g, label, r, 13, strong ? INK : PAPER, true, 1);
  v.push_back({r, id});
}

static void toggle(Graphics &g, float y, int id, const wchar_t *title, const wchar_t *sub, bool on, bool en = true) {
  RectF r(24, y, W - 48, 48);
  text(g, title, RectF(24, y + 2, 290, 22), 14, en ? PAPER : FOG, true);
  text(g, sub, RectF(24, y + 23, 300, 18), 12, FOG);
  RectF sw(W - 24 - 42, y + 11, 42, 24);
  box(g, sw, on ? LAMP : RAIL, 24);
  SolidBrush k(on ? INK : FOG);
  g.FillEllipse(&k, on ? sw.GetRight() - 21 : sw.X + 3, sw.Y + 3, 18.f, 18.f);
  if (en) btns.push_back({r, id});
}

static std::wstring group(const std::wstring &s, int n, wchar_t sep) {
  std::wstring o;
  for (size_t i = 0; i < s.size(); i++) { if (i && i % n == 0) o += sep; o += s[i]; }
  return o;
}

static void paintMain(Graphics &g, const GuiState &s) {
  btns.clear();
  g.Clear(INK);
  bridge(g, 24, 18, 34, LAMP);
  text(g, L"Ponte Remoto", RectF(68, 18, 220, 34), 19, PAPER, true);

  Color sc = s.kind == 3 ? LAMP : s.kind == 2 ? GREEN : s.kind == 1 ? FOG : RED;
  SolidBrush dot(sc);
  g.FillEllipse(&dot, 25.f, 73.f, 9.f, 9.f);
  text(g, wide(s.status), RectF(42, 66, W - 66, 22), 13, PAPER);

  bool have = s.id[0] != 0;
  box(g, RectF(24, 100, W - 48, 172), DECK, 28);
  text(g, L"ID di questo PC", RectF(42, 114, 200, 18), 12, FOG);
  text(g, have ? group(wide(s.id), 3, L' ') : L"…", RectF(42, 134, 240, 42), 32, PAPER, true, 0, L"Bahnschrift");
  Pen line(RAIL, 1);
  g.DrawLine(&line, 42.f, 186.f, W - 42.f, 186.f);
  text(g, L"Password", RectF(42, 196, 200, 18), 12, FOG);
  text(g, !have ? L"…" : showPw ? group(wide(s.pw), 4, L'-') : L"••••-••••-••••", RectF(42, 214, 230, 30), 21, PAPER, true, 0, L"Bahnschrift");
  if (have) {
    button(g, btns, RectF(W - 42 - 74, 140, 74, 30), L_COPYID, copied == 1 ? L"Copiato" : L"Copia");
    button(g, btns, RectF(W - 42 - 74, 208, 74, 30), L_COPYPW, copied == 2 ? L"Copiata" : L"Copia");
    RectF a(42, 246, 60, 18), b(110, 246, 160, 18);
    text(g, showPw ? L"Nascondi" : L"Mostra", a, 12, LAMP, true);
    text(g, L"Crea nuova password", b, 12, LAMP, true);
    btns.push_back({a, L_SHOW});
    btns.push_back({b, C_NEWPASS});
  }
  text(g, L"Scrivi questi due codici nell'app sul telefono. Restano validi finché non crei una nuova password.",
       RectF(24, 282, W - 48, 36), 12, FOG, false, 0, L"Segoe UI", true);

  float y = 326;
  toggle(g, y, C_ENABLE, L"Accetta collegamenti", L"Spegni per chiudere ogni accesso", s.enabled, have); y += 52;
  toggle(g, y, C_CONFIRM, L"Chiedi conferma sul PC", L"Dovrai premere Accetta ogni volta", s.confirm, have); y += 52;
  toggle(g, y, C_AWAKE, L"Tieni sveglio il PC", L"Lo schermo può comunque spegnersi", s.awake, have); y += 52;
  toggle(g, y, C_SERVICE, L"Accesso completo", s.busy ? L"Attendi…" : L"Anche login, blocco schermo e finestre UAC", s.service, have && !s.busy); y += 52;
  toggle(g, y, C_AUTOSTART, L"Avvia con Windows", s.service ? L"Incluso nell'accesso completo" : L"Dopo l'accesso al tuo account", s.autostart, have && !s.service);
  y += 58;
  if (s.kind == 3) button(g, btns, RectF(24, y, W - 48, 38), C_KICK, s.clients > 1 ? L"Disconnetti tutti i dispositivi" : L"Disconnetti il telefono", true);
  else text(g, L"Chiudendo la finestra il programma resta nell'area di notifica.", RectF(24, y + 6, W - 48, 20), 12, FOG);

  if (focusIx >= 0 && focusIx < (int)btns.size()) {
    RectF r = btns[focusIx].r; r.Inflate(3, 3);
    GraphicsPath p; rounded(p, r, 16); Pen pen(PAPER, 2); g.DrawPath(&pen, &p);
  }
}

static const int BW = 380;
static int barH(const GuiState &s) { return s.asking[0] ? 112 : 44; }

static void paintBar(Graphics &g, const GuiState &s) {
  barBtns.clear();
  g.Clear(DECK);
  Pen e(LAMP, 2); g.DrawRectangle(&e, 1.f, 1.f, BW - 2.f, barH(s) - 2.f);
  if (s.asking[0]) {
    text(g, wide(s.asking) + L" chiede di controllare il PC", RectF(16, 12, BW - 32, 24), 15, PAPER, true);
    text(g, L"Accetta solo se sei tu.", RectF(16, 36, BW - 32, 18), 12, FOG);
    button(g, barBtns, RectF(16, 64, 168, 34), C_REJECT, L"Rifiuta");
    button(g, barBtns, RectF(196, 64, 168, 34), C_ACCEPT, L"Accetta", true);
  } else {
    SolidBrush d(LAMP); g.FillEllipse(&d, 14.f, 17.f, 9.f, 9.f);
    text(g, s.clients > 1 ? std::to_wstring(s.clients) + L" dispositivi controllano il PC" : wide(s.client) + L" controlla il PC", RectF(32, 7, 230, 30), 13, PAPER, true);
    button(g, barBtns, RectF(BW - 110, 8, 100, 28), C_KICK, s.clients > 1 ? L"Scollega tutti" : L"Disconnetti");
  }
}

static void paint(HWND h) {
  PAINTSTRUCT ps;
  HDC dc = BeginPaint(h, &ps);
  RECT rc; GetClientRect(h, &rc);
  HDC mem = CreateCompatibleDC(dc);
  HBITMAP bm = CreateCompatibleBitmap(dc, rc.right, rc.bottom);
  HGDIOBJ o = SelectObject(mem, bm);
  {
    GuiState s; { std::lock_guard<std::mutex> l(mx); s = st; }
    Graphics g(mem);
    g.SetSmoothingMode(SmoothingModeAntiAlias);
    g.SetTextRenderingHint(TextRenderingHintClearTypeGridFit);
    g.ScaleTransform(dpi / 96.f, dpi / 96.f);
    if (h == wnd) paintMain(g, s); else paintBar(g, s);
  }
  BitBlt(dc, 0, 0, rc.right, rc.bottom, mem, 0, 0, SRCCOPY);
  SelectObject(mem, o); DeleteObject(bm); DeleteDC(mem);
  EndPaint(h, &ps);
}

static void tray(DWORD op) {
  NOTIFYICONDATAW n = {sizeof n};
  n.hWnd = wnd; n.uID = 1; n.uFlags = NIF_ICON | NIF_MESSAGE | NIF_TIP;
  n.uCallbackMessage = WM_TRAY; n.hIcon = ico;
  std::wstring t = L"Ponte Remoto";
  { std::lock_guard<std::mutex> l(mx); if (st.status[0]) t += L"\n" + wide(st.status); }
  wcsncpy(n.szTip, t.c_str(), 127);
  Shell_NotifyIconW(op, &n);
}

static void copyText(const std::string &s, int which) {
  if (!OpenClipboard(wnd)) return;
  std::wstring w = wide(s.c_str());
  HGLOBAL m = GlobalAlloc(GMEM_MOVEABLE, (w.size() + 1) * 2);
  memcpy(GlobalLock(m), w.c_str(), (w.size() + 1) * 2);
  GlobalUnlock(m);
  EmptyClipboard(); SetClipboardData(CF_UNICODETEXT, m); CloseClipboard();
  copied = which; SetTimer(wnd, 2, 1500, nullptr);
}

static void act(int id) {
  GuiState s; { std::lock_guard<std::mutex> l(mx); s = st; }
  switch (id) {
    case L_SHOW: showPw = !showPw; break;
    case L_COPYID: copyText(s.id, 1); break;
    case L_COPYPW: copyText(s.pw, 2); break;
    case L_OPEN: ShowWindow(wnd, SW_SHOWNORMAL); SetForegroundWindow(wnd); break;
    case L_QUIT: quitting = true; DestroyWindow(wnd); return;
    case C_NEWPASS:
      if (MessageBoxW(wnd, L"Creare una nuova password?\n\nI telefoni già abbinati dovranno inserirla di nuovo.", L"Ponte Remoto",
                      MB_OKCANCEL | MB_ICONQUESTION) != IDOK) return;
      goCommand(id); break;
    case C_SERVICE:
      if (MessageBoxW(wnd, s.service
            ? L"Disattivare l'accesso completo?\n\nIl servizio verrà rimosso. Potrai collegarti solo con questo programma aperto."
            : L"Attivare l'accesso completo?\n\nPonte Remoto verrà installato come servizio Windows: potrai collegarti anche dalla schermata di "
              L"login e usare le finestre di amministratore (UAC). Chi conosce ID e password avrà il controllo totale del PC.",
            L"Ponte Remoto", MB_OKCANCEL | MB_ICONWARNING) != IDOK) return;
      goCommand(id); break;
    default: goCommand(id);
  }
  InvalidateRect(wnd, nullptr, FALSE);
}

static int hit(std::vector<Btn> &v, LPARAM l) {
  float x = GET_X_LPARAM(l) * 96.f / dpi, y = GET_Y_LPARAM(l) * 96.f / dpi;
  for (auto &b : v) if (b.r.Contains(x, y)) return b.id;
  return 0;
}

static void placeBar(const GuiState &s) {
  bool want = s.client[0] || s.asking[0];
  if (!want) { ShowWindow(bar, SW_HIDE); return; }
  RECT wa; SystemParametersInfoW(SPI_GETWORKAREA, 0, &wa, 0);
  int w = MulDiv(BW, dpi, 96), h = MulDiv(barH(s), dpi, 96), m = MulDiv(12, dpi, 96);
  SetWindowPos(bar, HWND_TOPMOST, wa.right - w - m, wa.bottom - h - m, w, h, SWP_NOACTIVATE | SWP_SHOWWINDOW);
}

static LRESULT CALLBACK proc(HWND h, UINT m, WPARAM w, LPARAM l) {
  auto &v = h == bar ? barBtns : btns;
  if (m == tbMsg && h == wnd) { tray(NIM_ADD); return 0; }
  switch (m) {
    case WM_PAINT: paint(h); return 0;
    case WM_ERASEBKGND: return 1;
    case WM_MOUSEMOVE: {
      int id = hit(v, l);
      if (id != hoverId) { hoverId = id; InvalidateRect(h, nullptr, FALSE); }
      TRACKMOUSEEVENT t = {sizeof t, TME_LEAVE, h, 0}; TrackMouseEvent(&t);
      return 0;
    }
    case WM_MOUSELEAVE: hoverId = 0; InvalidateRect(h, nullptr, FALSE); return 0;
    case WM_SETCURSOR:
      if (LOWORD(l) == HTCLIENT) { SetCursor(LoadCursorW(nullptr, hoverId ? IDC_HAND : IDC_ARROW)); return TRUE; }
      break;
    case WM_LBUTTONUP: focusIx = -1; if (int id = hit(v, l)) act(id); return 0;
    case WM_MOUSEACTIVATE: if (h == bar) return MA_NOACTIVATE; break;
    case WM_GETDLGCODE: return DLGC_WANTALLKEYS;
    case WM_KEYDOWN:
      if (h != wnd || btns.empty()) break;
      if (w == VK_TAB) { int n = (int)btns.size(); focusIx = focusIx < 0 ? 0 : (focusIx + (GetKeyState(VK_SHIFT) < 0 ? n - 1 : 1)) % n; InvalidateRect(h, nullptr, FALSE); }
      else if ((w == VK_SPACE || w == VK_RETURN) && focusIx >= 0 && focusIx < (int)btns.size()) act(btns[focusIx].id);
      return 0;
    case WM_STATE: {
      static int lastKind = -1; static std::string last;
      GuiState s; { std::lock_guard<std::mutex> lk(mx); s = st; }
      std::string sig = std::string(s.client) + "|" + s.asking;
      InvalidateRect(wnd, nullptr, FALSE);
      if (sig != last) { last = sig; placeBar(s); InvalidateRect(bar, nullptr, FALSE); }
      if (s.kind != lastKind) { lastKind = s.kind; tray(NIM_MODIFY); }
      return 0;
    }
    case WM_ERR: { std::string *s = (std::string *)l; MessageBoxW(wnd, wide(s->c_str()).c_str(), L"Ponte Remoto", MB_ICONWARNING); delete s; return 0; }
    case WM_TIMER: if (w == 2) { copied = 0; KillTimer(h, 2); InvalidateRect(h, nullptr, FALSE); } return 0;
    case WM_TRAY:
      if (LOWORD(l) == WM_LBUTTONUP) act(L_OPEN);
      if (LOWORD(l) == WM_RBUTTONUP) {
        HMENU mn = CreatePopupMenu();
        AppendMenuW(mn, MF_STRING, L_OPEN, L"Apri Ponte Remoto");
        AppendMenuW(mn, MF_STRING, L_QUIT, L"Esci");
        POINT p; GetCursorPos(&p); SetForegroundWindow(h);
        int c = TrackPopupMenu(mn, TPM_RETURNCMD | TPM_RIGHTBUTTON, p.x, p.y, 0, h, nullptr);
        DestroyMenu(mn);
        if (c) act(c);
      }
      return 0;
    case WM_COMMAND: if (LOWORD(w) == L_OPEN) act(L_OPEN); return 0;
    case WM_DPICHANGED:
      if (h == wnd) {
        dpi = HIWORD(w); RECT *r = (RECT *)l;
        SetWindowPos(h, nullptr, r->left, r->top, r->right - r->left, r->bottom - r->top, SWP_NOZORDER | SWP_NOACTIVATE);
        InvalidateRect(h, nullptr, FALSE);
      }
      return 0;
    case WM_CLOSE: if (h == wnd) { ShowWindow(h, SW_HIDE); return 0; } return 0;
    case WM_BYE: quitting = true; DestroyWindow(wnd); return 0;
    case WM_DESTROY: if (h == wnd) { tray(NIM_DELETE); PostQuitMessage(0); } return 0;
  }
  return DefWindowProcW(h, m, w, l);
}

extern "C" void gui_set(const GuiState *s) {
  { std::lock_guard<std::mutex> l(mx); if (!memcmp(&st, s, sizeof st)) return; st = *s; }
  if (wnd) PostMessageW(wnd, WM_STATE, 0, 0);
}
extern "C" void gui_error(const char *s) { if (wnd) PostMessageW(wnd, WM_ERR, 0, (LPARAM) new std::string(s)); }
extern "C" void gui_quit(void) { if (wnd) PostMessageW(wnd, WM_BYE, 0, 0); }
extern "C" int gui_activate_existing(void) {
  HWND h = FindWindowW(L"PonteRemotoWnd", nullptr);
  if (h) { DWORD p; GetWindowThreadProcessId(h, &p); AllowSetForegroundWindow(p); PostMessageW(h, WM_COMMAND, L_OPEN, 0); }
  return h ? 0 : -1;
}

static int build;
extern "C" void gui_build(int b) { build = b; }
extern "C" int gui_replace_older(int mine) {
  HWND h = nullptr;
  for (int i = 0; i < 25 && !(h = FindWindowW(L"PonteRemotoWnd", nullptr)); i++) Sleep(100);
  if (!h || (int)(INT_PTR)GetPropW(h, L"PonteBuild") >= mine) return 0;  // le prime versioni non hanno il numero: vale 0
  return PostMessageW(h, WM_BYE, 0, 0) ? 1 : 0;
}

extern "C" int gui_run(int hidden) {
  inst = GetModuleHandleW(nullptr);
  ULONG_PTR tok; GdiplusStartupInput in;
  GdiplusStartup(&tok, &in, nullptr);
  tbMsg = RegisterWindowMessageW(L"TaskbarCreated");
  ico = LoadIconW(inst, MAKEINTRESOURCEW(1));
  if (!ico) ico = LoadIconW(nullptr, IDI_APPLICATION);
  WNDCLASSW c = {};
  c.lpfnWndProc = proc; c.hInstance = inst; c.hIcon = ico; c.lpszClassName = L"PonteRemotoWnd";
  RegisterClassW(&c);
  c.lpszClassName = L"PonteRemotoBarra";
  RegisterClassW(&c);
  HDC s = GetDC(nullptr); dpi = GetDeviceCaps(s, LOGPIXELSX); ReleaseDC(nullptr, s);
  DWORD style = WS_OVERLAPPED | WS_CAPTION | WS_SYSMENU | WS_MINIMIZEBOX;
  RECT r = {0, 0, MulDiv(W, dpi, 96), MulDiv(H, dpi, 96)};
  AdjustWindowRect(&r, style, FALSE);
  int ww = r.right - r.left, hh = r.bottom - r.top;
  RECT wa; SystemParametersInfoW(SPI_GETWORKAREA, 0, &wa, 0);
  bar = CreateWindowExW(WS_EX_TOPMOST | WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE, L"PonteRemotoBarra", L"Ponte Remoto: sessione", WS_POPUP,
                        0, 0, 10, 10, nullptr, nullptr, inst, nullptr);
  wnd = CreateWindowExW(0, L"PonteRemotoWnd", L"Ponte Remoto", style, wa.left + max(0, (int)(wa.right - wa.left - ww) / 2),
                        wa.top + max(0, (int)(wa.bottom - wa.top - hh) / 2), ww, hh, nullptr, nullptr, inst, nullptr);
  if (!wnd) return 1;
  SetPropW(wnd, L"PonteBuild", (HANDLE)(INT_PTR)build);
  tray(NIM_ADD);
  PostMessageW(wnd, WM_STATE, 0, 0);
  if (!hidden) { ShowWindow(wnd, SW_SHOWNORMAL); UpdateWindow(wnd); }
  MSG m;
  while (GetMessageW(&m, nullptr, 0, 0) > 0) { TranslateMessage(&m); DispatchMessageW(&m); }
  wnd = nullptr;
  return 0;
}
