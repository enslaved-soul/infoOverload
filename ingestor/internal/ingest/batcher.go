package ingest

import (
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/store"
)

var Ch = make(chan event.Event, 1000)

func ConsumeEvents(conn driver.Conn) {
	buffer := make([]event.Event, 0, 1000)
	ticker := time.NewTicker(5 * time.Second) // to remember, will put this in env file so user can balance between cost and level of staleness
	defer ticker.Stop()
	for {
		select {
		case ev := <-Ch:
			buffer = append(buffer, ev)
			if len(buffer) >= 1000 {
				store.FlushEvents(conn, buffer)
				buffer = buffer[:0]
			}
		case <-ticker.C:
			if len(buffer) > 0 {
				store.FlushEvents(conn, buffer)
				fmt.Print("FLushed using ticker")
				buffer = buffer[:0]
			}
		}

	}
}
