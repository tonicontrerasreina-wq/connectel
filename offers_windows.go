//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"sync"
	"time"
)

type storeOffer struct{ title, source, price, link string }

var offersState = struct {
	sync.Mutex
	entries   []storeOffer
	loading   bool
	updated   time.Time
	errorText string
}{}

func refreshOffers() {
	offersState.Lock()
	if offersState.loading || time.Since(offersState.updated) < 15*time.Minute {
		offersState.Unlock()
		return
	}
	offersState.loading = true
	offersState.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var entries []storeOffer
		var epic struct {
			Data struct {
				Catalog struct {
					SearchStore struct {
						Elements []struct {
							Title       string `json:"title"`
							ProductSlug string `json:"productSlug"`
							Price       struct {
								TotalPrice struct {
									DiscountPrice int `json:"discountPrice"`
									OriginalPrice int `json:"originalPrice"`
								} `json:"totalPrice"`
							} `json:"price"`
							Promotions struct {
								PromotionalOffers []struct {
									Offers []struct {
										Start time.Time `json:"startDate"`
										End   time.Time `json:"endDate"`
									} `json:"promotionalOffers"`
								} `json:"promotionalOffers"`
							} `json:"promotions"`
						} `json:"elements"`
					} `json:"searchStore"`
				} `json:"Catalog"`
			} `json:"data"`
		}
		data, epicErr := catalogRead(ctx, "https://store-site-backend-static.ak.epicgames.com/freeGamesPromotions?locale=es-ES&country=ES&allowCountries=ES")
		if epicErr == nil {
			epicErr = json.Unmarshal(data, &epic)
		}
		if epicErr == nil {
			for _, item := range epic.Data.Catalog.SearchStore.Elements {
				if item.Title == "" || item.Price.TotalPrice.DiscountPrice != 0 || item.Price.TotalPrice.OriginalPrice <= 0 {
					continue
				}
				active := false
				for _, group := range item.Promotions.PromotionalOffers {
					for _, promo := range group.Offers {
						if !time.Now().Before(promo.Start) && time.Now().Before(promo.End) {
							active = true
						}
					}
				}
				if active {
					entries = append(entries, storeOffer{item.Title, "Epic Games", "Gratis", "https://store.epicgames.com/es-ES/browse?q=" + url.QueryEscape(item.Title)})
				}
			}
		}
		var steam struct {
			Specials struct {
				Items []struct {
					ID       int    `json:"id"`
					Name     string `json:"name"`
					Final    int    `json:"final_price"`
					Currency string `json:"currency"`
					Discount int    `json:"discount_percent"`
				} `json:"items"`
			} `json:"specials"`
		}
		data, steamErr := catalogRead(ctx, "https://store.steampowered.com/api/featuredcategories?cc=es&l=spanish")
		if steamErr == nil {
			steamErr = json.Unmarshal(data, &steam)
		}
		if steamErr == nil {
			for _, item := range steam.Specials.Items {
				if item.ID > 0 && item.Name != "" && item.Currency == "EUR" && item.Discount > 0 {
					entries = append(entries, storeOffer{item.Name, "Steam", fmt.Sprintf("%.2f € · −%d%%", float64(item.Final)/100, item.Discount), "https://store.steampowered.com/app/" + strconv.Itoa(item.ID) + "/"})
				}
			}
		}
		offersState.Lock()
		offersState.entries = entries
		offersState.loading = false
		offersState.updated = time.Now()
		if epicErr != nil || steamErr != nil {
			offersState.errorText = "No se pudieron actualizar todas las tiendas. Inténtalo de nuevo más tarde."
		} else {
			offersState.errorText = ""
		}
		offersState.Unlock()
		pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
	}()
}

func drawOffers(hdc uintptr, w, h, scroll int) {
	refreshOffers()
	offersState.Lock()
	entries := append([]storeOffer(nil), offersState.entries...)
	loading, warning := offersState.loading, offersState.errorText
	offersState.Unlock()
	text(hdc, "Ofertas", rect{236, 22, int32(w - 260), 54}, fontTitle, cText, dtSingleLine|dtVCenter)
	drawVaultHeaderActions(hdc, w)
	text(hdc, "Gratis en Epic Games y ofertas de Steam · España", rect{236, 58, int32(w - 24), 90}, fontSmall, cMuted, dtSingleLine|dtVCenter)
	if warning != "" {
		text(hdc, warning, rect{236, 92, int32(w - 24), 120}, fontSmall, cWarn, dtSingleLine|dtEndEllipsis)
	}
	if len(entries) == 0 && loading {
		text(hdc, "Buscando ofertas…", rect{236, 130, int32(w - 24), 170}, fontBody, cMuted, dtSingleLine)
	}
	top, bottom := 126, h-16
	maxScroll := max(0, len(entries)*72-(bottom-top))
	scroll = max(0, min(scroll, maxScroll))
	ns.Lock()
	ns.ScrollY, ns.MaxScroll = scroll, maxScroll
	ns.Unlock()
	setScrollRange(mainHWND, maxScroll, max(1, bottom-top), scroll)
	drawScrollableLayer(hdc, rect{220, int32(top), int32(w), int32(bottom)}, func() {
		for i, item := range entries {
			y := top + i*72 - scroll
			if y+64 <= top || y >= bottom {
				continue
			}
			r := rect{236, int32(y), int32(w - 24), int32(y + 64)}
			drawGlassPanel(hdc, r, 16, 0)
			text(hdc, item.title, rect{r.Left + 16, r.Top + 5, r.Right - 240, r.Top + 34}, fontCard, cText, dtSingleLine|dtVCenter|dtEndEllipsis)
			text(hdc, item.source+" · "+item.price, rect{r.Left + 16, r.Top + 34, r.Right - 200, r.Bottom - 4}, fontSmall, cMuted, dtSingleLine|dtVCenter)
			button := rect{r.Right - 134, r.Top + 13, r.Right - 12, r.Bottom - 13}
			drawButton(hdc, button, "Ver oferta", true)
			actionHits = append(actionHits, hitRect{R: visibleCardRect(button, top, bottom), Key: "offer_url", Text: item.link})
		}
	})
}
