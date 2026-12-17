package jellyfin

import (
	"context"
	"fmt"
	"net/url"
)

// FetchItemDetails reads an item as the user sees it, with the collections
// that include it on Jellyfin 12 or later. When the collections cannot be
// read, the item is returned without them and with a note that says so. The
// error is the item request's.
func FetchItemDetails(ctx context.Context, client Client, itemID, userID string) (DetailedItemOutput, error) {
	return FetchItemDetailsWithPeopleLimit(ctx, client, itemID, userID, MaxPeopleInDetail)
}

// FetchItemDetailsWithPeopleLimit is FetchItemDetails with a custom peopleLimit
// for DetailedItemFromWithPeopleLimit.
func FetchItemDetailsWithPeopleLimit(ctx context.Context, client Client, itemID, userID string, peopleLimit int) (DetailedItemOutput, error) {
	var raw map[string]any
	endpoint := fmt.Sprintf("/Items/%s", SanitizeID(itemID))
	if err := client.Get(ctx, endpoint, url.Values{"UserId": {userID}}, &raw); err != nil {
		return DetailedItemOutput{}, err
	}
	return EnrichDetailedItem(ctx, client, raw, itemID, userID, peopleLimit), nil
}

// EnrichDetailedItem builds a DetailedItemOutput from a raw Jellyfin item map
// and attaches collection membership on Jellyfin 12 or later.
func EnrichDetailedItem(ctx context.Context, client Client, raw map[string]any, itemID, userID string, peopleLimit int) DetailedItemOutput {
	item := DetailedItemFromWithPeopleLimit(raw, peopleLimit)
	resolvedID := item.ID
	if resolvedID == "" {
		resolvedID = itemID
	}
	collections, skipNote, err := itemCollections(ctx, client, resolvedID, userID)
	if err != nil {
		item.Notes = append(item.Notes, fmt.Sprintf("The collections that include this item could not be listed: %v", err))
	} else if skipNote != "" {
		item.Notes = append(item.Notes, skipNote)
	}
	item.IncludedInCollections = collections
	return item
}

// itemCollections lists the collections that include an item, as an empty
// list for none. On a server older than 12.0, which lacks the route, or when
// the version is unknown, it returns nil, a note explaining why, and no error.
func itemCollections(ctx context.Context, client Client, itemID, userID string) (*[]CollectionRef, string, error) {
	v, err := client.ServerVersion(ctx)
	if err != nil {
		return nil, "The server version could not be read, so collection membership was not checked.", nil
	}
	if !v.AtLeast(12, 0) {
		return nil, "Listing the collections that include an item requires Jellyfin 12.0 or later.", nil
	}
	var result map[string]any
	endpoint := fmt.Sprintf("/Items/%s/Collections", SanitizeID(itemID))
	if err := client.Get(ctx, endpoint, url.Values{"UserId": {userID}}, &result); err != nil {
		return nil, "", fmt.Errorf("listing the collections that include item %s: %w", itemID, err)
	}
	raw := ToSlice(result["Items"])
	collections := make([]CollectionRef, 0, len(raw))
	for _, c := range raw {
		m := ToMap(c)
		if m == nil {
			continue
		}
		collections = append(collections, CollectionRef{ID: GetString(m, "Id"), Name: GetString(m, "Name")})
	}
	return &collections, "", nil
}
