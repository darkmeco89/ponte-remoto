#pragma once
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif

typedef struct { int x, y, w, h, primary; } Mon;

int  desk_sync(void);              // aggancia il thread al desktop attivo (login, UAC, utente)
int  mon_list(Mon *out, int max);

typedef struct Cap Cap;
Cap *cap_new(void);
void cap_free(Cap *);
// 0 = invariato, 1 = cambiato, <0 = errore. cx/cy: cursore 0..65534, 65535 = fuori.
int  cap_grab(Cap *, int x, int y, int w, int h, int maxw, int maxh, int force, int *ow, int *oh, int *cx, int *cy);
// Fasce orizzontali cambiate nell'ultima cattura (sinistra, alto, destra, basso), in pixel
// dell'immagine ridotta. Restituisce quante sono, al massimo max.
int  cap_bands(Cap *, int *ltrb, int max);
// Con hide il puntatore non entra nel video: lo disegna il telefono. cap_cursor ne dice la forma.
void cap_hide_cursor(Cap *, int hide);
int  cap_cursor(Cap *);  // 0 nascosto, 1 freccia, 2 testo, 3 mano, 4 <->, 5 su/giu', 6 \\, 7 /, 8 sposta, 9 attesa, 10 croce
uint8_t *cap_pixels(Cap *);        // BGRA, ow*oh*4
int  cap_encode(Cap *, int kbps, int fps, int key, uint8_t **data, int *isKey);  // byte H.264, <0 errore

void in_move(int x, int y);
void in_rel(int dx, int dy, int l, int t, int r, int b);
void in_button(int btn, int down);
void in_wheel(int dx, int dy);
void in_vk(int vk, int down);
int  in_char_vk(int ch);           // VkKeyScan
void in_unicode(int ch);

// Cursore di scrittura del programma in primo piano, in pixel dello schermo.
// 1 = dichiarato da Windows, 2 = dall'accessibilita', 0 = sconosciuto. Puo' attendere il programma: thread a parte.
int  caret_get(int *x, int *y, int *h);

int  clip_get(char **utf8);        // lunghezza, da liberare con free
int  clip_set(const char *utf8);
uint32_t clip_seq(void);

typedef struct Aud Aud;
Aud *aud_open(void);
int  aud_read(Aud *, int16_t *out, int max);   // campioni mono 24 kHz
void aud_close(Aud *);

void awake(int system, int display);
int  lock_pc(void);
int  send_sas(void);

typedef struct {
  char id[16], pw[32], status[160], client[96], asking[96];
  int kind;       // 0 spento, 1 in collegamento, 2 pronto, 3 connesso
  int enabled, awake, service, autostart, busy, confirm, clients;
} GuiState;
void gui_set(const GuiState *);
int  gui_run(int hidden);
void gui_error(const char *utf8);
void gui_quit(void);
int  gui_activate_existing(void);
void gui_build(int build);
int  gui_replace_older(int build);  // 1 = una versione piu' vecchia si sta chiudendo
#ifdef __cplusplus
}
#endif
