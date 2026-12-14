package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// shapesMaxPerPacket caps the shapes in one PrimitiveShapes packet.
const shapesMaxPerPacket = 128

// removeShape returns the shape that deletes the client's shape with this network ID.
func removeShape(id uint64) protocol.PrimitiveShape {
	return protocol.PrimitiveShape{NetworkID: id, ExtraShapeData: &protocol.LastShape{}}
}

// sendShapesBatched sends shapes to the client in packets of at most shapesMaxPerPacket.
func sendShapesBatched(ctx Ctx, shapes []protocol.PrimitiveShape) error {
	for i := 0; i < len(shapes); i += shapesMaxPerPacket {
		end := min(i+shapesMaxPerPacket, len(shapes))
		chunk := make([]protocol.PrimitiveShape, end-i)
		copy(chunk, shapes[i:end])
		if err := ctx.SendToClient(&packet.PrimitiveShapes{Shapes: chunk}); err != nil {
			return err
		}
	}
	return nil
}
