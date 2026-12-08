package yakgrpc

import (
	"context"
	"fmt"
	"image"

	"github.com/yaklang/yaklang/common/ai/aid/aicommon"
	"github.com/yaklang/yaklang/common/ai/aid/aimedia"
	"github.com/yaklang/yaklang/common/schema"
	"github.com/yaklang/yaklang/common/yakgrpc/ypb"
)

func (s *Server) ReadAIImage(ctx context.Context, req *ypb.AIImageRequest) (*ypb.AIImageResponse, error) {
	if req.GetSessionID() == "" || req.GetImageID() == "" {
		return nil, fmt.Errorf("session and image IDs are required")
	}
	scope := req.GetScope()
	if scope == "" {
		scope = req.GetSessionID()
	}
	observation, err := s.findSessionAIImage(ctx, req.GetSessionID(), scope, req.GetImageID())
	if err != nil {
		return nil, err
	}
	img := observation.Image
	switch req.GetVariant() {
	case "", "thumbnail":
		view, err := aimedia.Derive(ctx, img, image.Rectangle{}, 480)
		if err != nil {
			return nil, err
		}
		img = view.Image
	case "original":
	case "model":
		// Compatibility alias: return a standard overview of the retained image.
		view, err := aimedia.Derive(ctx, img, image.Rectangle{}, 1536)
		if err != nil {
			return nil, err
		}
		img = view.Image
	default:
		return nil, fmt.Errorf("unknown image variant")
	}
	raw, err := img.Bytes(ctx)
	if err != nil {
		return nil, err
	}
	return &ypb.AIImageResponse{Data: raw, MIMEType: img.MIMEType, Width: int64(img.Width), Height: int64(img.Height), ImageID: observation.ID}, nil
}

func (s *Server) findSessionAIImage(ctx context.Context, sessionID, scope, imageID string) (aimedia.Resource, error) {
	findInWorkspace := func(workdir string) (aimedia.Resource, error) {
		if err := ctx.Err(); err != nil {
			return aimedia.Resource{}, err
		}
		store, err := aimedia.OpenCatalog(aicommon.ImageCatalogDirectory(workdir, scope))
		if err != nil {
			return aimedia.Resource{}, err
		}
		owner := store.Owner()
		if owner != "" && owner != sessionID {
			if scope != sessionID {
				return aimedia.Resource{}, fmt.Errorf("image scope is not owned by this session")
			}
			return aimedia.Resource{}, fmt.Errorf("image context belongs to a different session")
		}
		if scope != sessionID && owner == "" {
			return aimedia.Resource{}, nil
		}
		resource, _ := store.Find(imageID)
		return resource, nil
	}

	var liveWorkdir string
	if provider, ok := s.getReActSessionRuntime().(interface {
		ImageWorkDirForSession(string) string
	}); ok {
		liveWorkdir = provider.ImageWorkDirForSession(sessionID)
		if liveWorkdir != "" {
			if resource, err := findInWorkspace(liveWorkdir); err != nil || resource.Image != nil {
				return resource, err
			}
		}
	}

	// A reconnected session may have a newer runtime with an empty or different
	// workspace. Retained previews still belong to the session that produced them.
	var workdirs []string
	if err := s.GetProjectDatabase().Model(&schema.AIAgentRuntime{}).
		Where("persistent_session = ? AND work_dir <> ''", sessionID).
		Group("work_dir").Order("MAX(id) DESC").Pluck("work_dir", &workdirs).Error; err != nil {
		return aimedia.Resource{}, err
	}
	if liveWorkdir == "" && len(workdirs) == 0 {
		return aimedia.Resource{}, fmt.Errorf("session image workspace is unavailable")
	}
	for _, workdir := range workdirs {
		if workdir == liveWorkdir {
			continue
		}
		if resource, err := findInWorkspace(workdir); err != nil || resource.Image != nil {
			return resource, err
		}
	}
	return aimedia.Resource{}, fmt.Errorf("image is not visible in this session")
}
