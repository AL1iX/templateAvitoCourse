package convert

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	tripv1 "github.com/AL1iX/templateAvitoCourse/internal/generated/trip/v1"
)

func TestTripAndPositionConvertNilAndZeroDates(t *testing.T) {
	require.Nil(t, Trip(nil))
	require.Nil(t, Position(nil))

	var zero time.Time
	gotTrip := Trip(trip.Restore("trip", "user", "driver", trip.Point{}, trip.Point{},
		0, trip.StatusActive, zero, nil, &zero))
	require.Nil(t, gotTrip.GetStartedAt())
	require.Nil(t, gotTrip.GetFinishedAt())
	require.Nil(t, gotTrip.GetLastPositionAt())

	gotPosition := Position(trip.RestorePosition(1, "trip", trip.Point{}, zero))
	require.Nil(t, gotPosition.GetRecordedAt())
}

func TestParsePoint(t *testing.T) {
	got, err := ParsePoint("point", &tripv1.Coordinates{Latitude: proto.Float64(1.5), Longitude: proto.Float64(-3.2)})
	require.NoError(t, err)
	require.Equal(t, trip.Point{Latitude: 1.5, Longitude: -3.2}, got)

	for _, invalid := range []*tripv1.Coordinates{nil, {}, {Latitude: proto.Float64(0)}, {Longitude: proto.Float64(0)}} {
		_, err = ParsePoint("point", invalid)
		require.ErrorAs(t, err, new(*trip.ValidationError))
	}

	got, err = ParsePoint("point", &tripv1.Coordinates{Latitude: proto.Float64(0), Longitude: proto.Float64(0)})
	require.NoError(t, err)
	require.Equal(t, trip.Point{}, got)
}

func TestParseRecordedAtDistinguishesMissingFromEpoch(t *testing.T) {
	_, err := ParseRecordedAt(nil)
	require.ErrorAs(t, err, new(*trip.ValidationError))

	recordedAt, err := ParseRecordedAt(&timestamppb.Timestamp{})
	require.NoError(t, err)
	require.Equal(t, time.Unix(0, 0).UTC(), recordedAt)
}
