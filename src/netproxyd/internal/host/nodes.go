package host

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/catalog"
)

// NodeAppend 和 NodeImport 只接受节点内容，不读取客户端指定的文件路径。
func NodeAppend(ctx context.Context, options Options, groupID, content string, allowInsecure bool) (catalog.MutationResult, error) {
	return nodeAppend(ctx, options, groupID, "append", content, allowInsecure)
}

func NodeImport(ctx context.Context, options Options, groupID, content string, allowInsecure bool) (catalog.MutationResult, error) {
	return nodeAppend(ctx, options, groupID, "import", content, allowInsecure)
}

func nodeAppend(ctx context.Context, options Options, groupID, action, content string, allowInsecure bool) (mutation catalog.MutationResult, err error) {
	message := "节点添加"
	if action == "import" {
		message = "节点导入"
	}
	defer func() { logOperation(options, "node", "node."+action, message, mutation.Revision > 0, err) }()
	options, release, err := lockCatalogChange(ctx, options)
	if err != nil {
		return catalog.MutationResult{}, err
	}
	defer release()
	meta, err := catalog.PrivateMetadata(ctx, options.CatalogRoot, groupID)
	if err != nil {
		return catalog.MutationResult{}, err
	}
	if meta.ID != groupID || meta.Type != "local" {
		return catalog.MutationResult{}, errors.New("请选择本地分组")
	}
	change := resourceChange{options: options, id: groupID}
	result, err := catalog.AppendNode(ctx, catalog.MutationOptions{
		Input:         content,
		GroupDir:      filepath.Join(options.CatalogRoot, groupID),
		GroupID:       groupID,
		Type:          "local",
		AllowInsecure: allowInsecure,
		Validate:      change.validate,
	})
	return change.finish(ctx, "node", result, err)
}

// NodeEdit 原子替换指定分组的节点。
func NodeEdit(ctx context.Context, options Options, groupID, tag, input string, allowInsecure bool) (mutation catalog.MutationResult, err error) {
	return mutateReferencedNode(ctx, options, groupID, tag, "edit", allowInsecure, func(ctx context.Context, mutationOptions catalog.MutationOptions) (catalog.MutationResult, error) {
		mutationOptions.Input = input
		return catalog.EditNode(ctx, mutationOptions)
	})
}

// NodeRemove 删除指定资源节点。
func NodeRemove(ctx context.Context, options Options, groupID, tag string) (mutation catalog.MutationResult, err error) {
	return mutateReferencedNode(ctx, options, groupID, tag, "remove", false, catalog.RemoveNode)
}

func mutateReferencedNode(ctx context.Context, options Options, groupID, tag, action string, allowInsecure bool,
	mutate func(context.Context, catalog.MutationOptions) (catalog.MutationResult, error),
) (mutation catalog.MutationResult, err error) {
	message := "节点编辑"
	if action == "remove" {
		message = "节点删除"
	}
	defer func() { logOperation(options, "node", "node."+action, message, mutation.Revision > 0, err) }()
	options, release, err := lockCatalogChange(ctx, options)
	if err != nil {
		return catalog.MutationResult{}, err
	}
	defer release()
	groupID, err = catalog.ResolveGroup(ctx, options.CatalogRoot, groupID)
	if err != nil {
		return catalog.MutationResult{}, err
	}
	change := resourceChange{options: options, id: groupID}
	result, err := mutate(ctx, catalog.MutationOptions{
		GroupDir:      filepath.Join(options.CatalogRoot, groupID),
		GroupID:       groupID,
		Tag:           tag,
		AllowInsecure: allowInsecure,
		Validate:      change.validate,
	})
	return change.finish(ctx, "node", result, err)
}
