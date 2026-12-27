package main

import (
	"context"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

type server struct {
	pluginv1.UnimplementedMetadataProviderServer
	id     string   // provider ID key, the manifest's capability ID
	sites  []string // the sites this plugin speaks for
	lookup *Lookup
}

func (s *server) speaksFor(r *Record) bool {
	for _, site := range s.sites {
		if r.Found[site] {
			return true
		}
	}
	return false
}

// films returns the films with this code that this plugin's own sites list.
// An outage is an error, never "no such title", so Silo tries again later.
func (s *server) films(ctx context.Context, code Code) ([]*Record, error) {
	res, err := s.lookup.Get(ctx, code)
	if err != nil {
		return nil, status.FromContextError(err).Err()
	}
	var out []*Record
	for _, r := range res.Records {
		if s.speaksFor(r) {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		for _, site := range s.sites {
			if err := res.Errs[site]; err != nil {
				return nil, status.Errorf(codes.Unavailable, "%s: %v", site, err)
			}
		}
	}
	return out, nil
}

// filmID is the code, with the release date added so that films sharing a code
// have different IDs: "MIDA-533@2026-02-27".
func filmID(r *Record) string {
	id := r.Code.Shop + r.Code.String()
	if r.Date != "" {
		id += "@" + r.Date
	}
	return id
}

func (s *server) film(ctx context.Context, id string) (*Record, error) {
	text, date, _ := strings.Cut(id, "@")
	code, ok := ExtractCode(text)
	if !ok {
		return nil, nil
	}
	records, err := s.films(ctx, code)
	if err != nil || len(records) == 0 {
		return nil, err
	}
	for _, r := range records {
		if r.Date == date {
			return r, nil
		}
	}
	if len(records) == 1 {
		return records[0], nil // the site corrected the date
	}
	return nil, nil
}

func displayTitle(r *Record) string { return strings.TrimSpace(r.Code.String() + " " + r.Title) }

func (s *server) providerIDs(r *Record) *structpb.Struct {
	return &structpb.Struct{Fields: map[string]*structpb.Value{s.id: structpb.NewStringValue(filmID(r))}}
}

func (s *server) Search(ctx context.Context, req *pluginv1.SearchMetadataRequest) (*pluginv1.SearchMetadataResponse, error) {
	resp := &pluginv1.SearchMetadataResponse{}
	if !isMovie(req.GetItemType()) {
		return resp, nil
	}
	var records []*Record
	if id := req.GetProviderIds().GetFields()[s.id].GetStringValue(); id != "" {
		r, err := s.film(ctx, id)
		if err != nil {
			return nil, err
		}
		if r != nil {
			records = []*Record{r}
		}
	}
	if records == nil {
		code, ok := ExtractCode(req.GetQuery())
		if !ok {
			return resp, nil
		}
		var err error
		if records, err = s.films(ctx, code); err != nil {
			return nil, err
		}
	}
	for _, r := range records {
		resp.Results = append(resp.Results, &pluginv1.ProviderSearchResult{
			ProviderId:       filmID(r),
			ProviderIds:      s.providerIDs(r),
			ItemType:         req.GetItemType(),
			Title:            displayTitle(r),
			OriginalTitle:    r.Title,
			OriginalLanguage: "ja",
			Year:             int32(r.Year()),
			Overview:         r.Overview,
			ImageUrl:         r.Poster,
			// The code is the film's identity, so the name that carried it is
			// a name for this film. Without this Silo compares "MOODYZ
			// #MIDA-533 - MIDA-533" with a Japanese title and rejects it.
			TitleAliases: []*pluginv1.TitleAlias{
				{Title: r.Code.String(), Kind: "alternate"},
				{Title: req.GetQuery(), Kind: "alternate"},
			},
		})
	}
	return resp, nil
}

func isMovie(t string) bool {
	t = strings.ToLower(strings.TrimSpace(t))
	return t == "" || t == "movie" || t == "movies"
}

func (s *server) requested(ctx context.Context, itemType, id string, ids *structpb.Struct) (*Record, error) {
	if !isMovie(itemType) {
		return nil, nil
	}
	if id == "" {
		id = ids.GetFields()[s.id].GetStringValue()
	}
	if id == "" {
		// A match keeps only the first plugin's ID. The JavBus manifest lists
		// "jav" in lookup_provider_ids so that it still adds its genres.
		id = ids.GetFields()["jav"].GetStringValue()
	}
	return s.film(ctx, id)
}

func (s *server) GetMetadata(ctx context.Context, req *pluginv1.GetMetadataRequest) (*pluginv1.GetMetadataResponse, error) {
	r, err := s.requested(ctx, req.GetItemType(), req.GetProviderId(), req.GetProviderIds())
	if err != nil {
		return nil, err
	}
	if r == nil {
		return &pluginv1.GetMetadataResponse{}, nil
	}
	item := &pluginv1.MetadataItem{
		ProviderId:       filmID(r),
		ProviderIds:      s.providerIDs(r),
		ItemType:         req.GetItemType(),
		Title:            displayTitle(r),
		OriginalTitle:    r.Title,
		SortTitle:        r.Code.String(),
		OriginalLanguage: "ja",
		Year:             int32(r.Year()),
		ReleaseDate:      r.Date,
		Overview:         r.Overview,
		Runtime:          int32(r.Runtime),
		Genres:           r.Genres,
		Countries:        []string{"JP"},
		ContentRating:    "R18+",
		PosterPath:       r.Poster,
		BackdropPath:     r.Cover,
		TitleAliases:     []*pluginv1.TitleAlias{{Title: r.Code.String(), Kind: "alternate"}},
	}
	if r.Overview != "" {
		item.OverviewLanguage = "ja"
	}
	if r.Studio != "" {
		item.Studios = append(item.Studios, r.Studio)
	}
	if r.Label != "" && r.Label != r.Studio {
		item.Studios = append(item.Studios, r.Label)
	}
	if r.Series != "" {
		item.Metadata = &structpb.Struct{Fields: map[string]*structpb.Value{
			"keywords": structpb.NewListValue(&structpb.ListValue{Values: []*structpb.Value{structpb.NewStringValue(r.Series)}}),
		}}
	}
	if s.id == "javbus" && r.Found["avbase"] {
		// JAV Metadata supplies this cast. Sending it twice could list a
		// person twice, once in each spelling.
		return &pluginv1.GetMetadataResponse{Item: item}, nil
	}
	for i, p := range r.Cast {
		name := p.Roman
		if name == "" {
			name = p.Name
		}
		item.People = append(item.People, &pluginv1.PersonRecord{
			Name: name, Kind: "Actor", SortOrder: int32(i), PhotoPath: p.Photo,
		})
	}
	if r.Director != "" {
		item.People = append(item.People, &pluginv1.PersonRecord{
			Name: r.Director, Kind: "Director", SortOrder: int32(len(r.Cast)),
		})
	}
	return &pluginv1.GetMetadataResponse{Item: item}, nil
}

func (s *server) GetImages(ctx context.Context, req *pluginv1.GetImagesRequest) (*pluginv1.GetImagesResponse, error) {
	r, err := s.requested(ctx, req.GetItemType(), req.GetProviderId(), req.GetProviderIds())
	if err != nil {
		return nil, err
	}
	resp := &pluginv1.GetImagesResponse{}
	if r == nil {
		return resp, nil
	}
	if r.Poster != "" {
		resp.Images = append(resp.Images, &pluginv1.ImageRecord{Kind: "poster", Url: r.Poster})
	}
	if r.Cover != "" {
		resp.Images = append(resp.Images, &pluginv1.ImageRecord{Kind: "backdrop", Url: r.Cover})
	}
	return resp, nil
}
